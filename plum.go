package goplum

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"chameth.com/goplum/config"
	"chameth.com/goplum/internal"
)

var (
	runners = flag.Int("runners", 4, "Number of runners to use to execute checks concurrently")
)

type CheckSettings struct {
	Alerts           []string
	Groups           []string
	Interval         time.Duration
	Timeout          time.Duration
	Reminder         time.Duration
	GoodThreshold    int `config:"good_threshold"`
	FailingThreshold int `config:"failing_threshold"`
	Link             string
	Message          string
}

type Group struct {
	Name        string
	AlertLimit  int           `config:"alert_limit"`
	AlertWindow time.Duration `config:"alert_window"`

	// defaults is the group's raw defaults block, so that only the keys it sets are applied over other defaults.
	defaults map[string]any

	mu           sync.Mutex
	alertHistory []time.Time
}

func (g *Group) canSendAlert() bool {
	if g.AlertLimit <= 0 {
		return true
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.pruneAlertHistory(time.Now())
	return len(g.alertHistory) < g.AlertLimit
}

// recordAlert counts an alert against the group's limit, and reports whether it was the last one allowed before
// alerts are suppressed.
func (g *Group) recordAlert(now time.Time) bool {
	if g.AlertLimit <= 0 {
		return false
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.pruneAlertHistory(now)
	g.alertHistory = append(g.alertHistory, now)
	return len(g.alertHistory) == g.AlertLimit
}

// releaseAlert stops counting an alert recorded at the given time. It may have already left the window.
func (g *Group) releaseAlert(recorded time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if i := slices.IndexFunc(g.alertHistory, recorded.Equal); i >= 0 {
		g.alertHistory = slices.Delete(g.alertHistory, i, i+1)
	}
}

func (g *Group) pruneAlertHistory(now time.Time) {
	windowStart := now.Add(-g.AlertWindow)
	g.alertHistory = slices.DeleteFunc(g.alertHistory, func(t time.Time) bool { return !t.After(windowStart) })
}

func (c CheckSettings) Copy() CheckSettings {
	alerts := make([]string, len(c.Alerts))
	copy(alerts, c.Alerts)

	groups := make([]string, len(c.Groups))
	copy(groups, c.Groups)

	return CheckSettings{
		Alerts:           alerts,
		Groups:           groups,
		Interval:         c.Interval,
		Timeout:          c.Timeout,
		Reminder:         c.Reminder,
		GoodThreshold:    c.GoodThreshold,
		FailingThreshold: c.FailingThreshold,
		Link:             c.Link,
		Message:          c.Message,
	}
}

var DefaultSettings = CheckSettings{
	Alerts:           []string{"*"},
	Interval:         time.Second * 30,
	Timeout:          time.Second * 20,
	GoodThreshold:    2,
	FailingThreshold: 2,
}

type CheckListener func(*ScheduledCheck, Result)

type Plum struct {
	Alerts        map[string]Alert
	Checks        map[string]*ScheduledCheck
	Groups        map[string]*Group
	plugins       map[string]Plugin
	usedPlugins   map[string]bool
	checkDefaults CheckSettings
	scheduled     chan *ScheduledCheck
	wake          chan struct{}

	// alertLimitMutex makes checking and recording alerts against groups' limits atomic across all groups.
	alertLimitMutex sync.Mutex

	listenerMutex  sync.RWMutex
	checkListeners map[reflect.Value]CheckListener
}

func NewPlum() *Plum {
	plum := &Plum{
		plugins:        make(map[string]Plugin),
		usedPlugins:    make(map[string]bool),
		Alerts:         make(map[string]Alert),
		Checks:         make(map[string]*ScheduledCheck),
		Groups:         make(map[string]*Group),
		checkDefaults:  DefaultSettings.Copy(),
		scheduled:      make(chan *ScheduledCheck, 100),
		wake:           make(chan struct{}, 1),
		checkListeners: make(map[reflect.Value]CheckListener),
	}

	plum.AddCheckListener(plum.updateStatus)
	plum.AddCheckListener(plum.logCheck)

	return plum
}

func (p *Plum) RegisterPlugins(plugins map[string]Plugin) {
	for n := range plugins {
		p.RegisterPlugin(n, plugins[n])
	}
}

func (p *Plum) RegisterPlugin(name string, plugin Plugin) {
	p.plugins[name] = plugin
}

func (p *Plum) ReadConfig(path string) error {
	parser, err := config.Load(path)
	if err != nil {
		return err
	}

	if err := internal.DecodeSettings(&parser.DefaultSettings, &p.checkDefaults); err != nil {
		return fmt.Errorf("unable to merge default settings from %s: %v", path, err)
	}

	if err := p.addAlerts(parser.AlertBlocks); err != nil {
		return err
	}

	if err := p.addGroups(parser.GroupBlocks); err != nil {
		return err
	}

	if err := p.addChecks(parser.CheckBlocks); err != nil {
		return err
	}

	if err := p.configurePlugins(parser.PluginSettings); err != nil {
		return err
	}

	return nil
}

func (p *Plum) RestoreState(tombStonePath string) error {
	ts, err := LoadTombStone(tombStonePath)
	if err != nil {
		return err
	}

	return ts.Restore(p.Checks)
}

func (p *Plum) SaveState(tombStonePath string) error {
	return NewTombStone(p.Checks).Save(tombStonePath)
}

// StartPlugins starts the long-lived work of each plugin used by the config, which runs until ctx is cancelled. The
// returned channel is closed once all of that work has stopped.
func (p *Plum) StartPlugins(ctx context.Context) (<-chan struct{}, error) {
	var running sync.WaitGroup
	for name := range p.usedPlugins {
		if s, ok := p.plugins[name].(Starter); ok {
			stopped, err := s.Start(ctx)
			if err != nil {
				return nil, fmt.Errorf("unable to start plugin %s: %w", name, err)
			}
			running.Go(func() { <-stopped })
		}
	}

	stopped := make(chan struct{})
	go func() {
		running.Wait()
		close(stopped)
	}()
	return stopped, nil
}

// Run schedules checks until ctx is cancelled, then waits for any running checks and alerts to finish. Cancelling ctx
// also interrupts the running checks, and their results are discarded.
func (p *Plum) Run(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()

	for range *runners {
		workers.Go(
			func() {
				p.processScheduledChecks(ctx)
			},
		)
	}

	for {
		earliest := time.Now().Add(time.Hour)
		for i := range p.Checks {
			c := p.Checks[i]

			c.mu.Lock()
			suspended := c.Suspended
			remaining := c.remaining()
			due := !suspended && remaining <= 0
			if due {
				c.Scheduled = true
				remaining = c.remaining()
			}
			c.mu.Unlock()

			if suspended {
				// If a check is suspended, don't wait more than a minute before we check again.
				if next := time.Now().Add(time.Minute); next.Before(earliest) {
					earliest = next
				}
				continue
			}

			if due {
				select {
				case p.scheduled <- c:
				case <-ctx.Done():
					return
				}
			}

			if next := time.Now().Add(remaining); next.Before(earliest) {
				earliest = next
			}
		}

		select {
		case <-time.After(time.Until(earliest)):
		case <-p.wake:
		case <-ctx.Done():
			return
		}
	}
}

func (p *Plum) RunCheck(c *ScheduledCheck) {
	p.runCheck(context.Background(), c)
}

func (p *Plum) RaiseAlerts(c *ScheduledCheck, previousState CheckState) {
	c.mu.Lock()
	lastResult, newState := c.History[0], c.State
	c.mu.Unlock()

	p.raiseAlerts(c, lastResult, previousState, newState, false)
}

// AlertsMatching returns the alerts whose names match any of the given names, which may contain '*' wildcards. Names
// of "-" are ignored, so that a check can be configured to send no alerts.
func (p *Plum) AlertsMatching(names []string) []Alert {
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == "-" })
	if len(names) == 0 {
		return nil
	}

	var res []Alert
	re := regexpForWildcards(names)
	for j := range p.Alerts {
		if re.MatchString(j) {
			res = append(res, p.Alerts[j])
		}
	}
	return res
}

func (p *Plum) AddCheckListener(listener CheckListener) {
	p.listenerMutex.Lock()
	defer p.listenerMutex.Unlock()
	p.checkListeners[reflect.ValueOf(listener)] = listener
}

func (p *Plum) RemoveCheckListener(listener CheckListener) {
	p.listenerMutex.Lock()
	defer p.listenerMutex.Unlock()
	delete(p.checkListeners, reflect.ValueOf(listener))
}

// Suspend sets the check with the given name to be suspended (i.e., it won't run until unsuspended).
// Returns the modified check, or nil if the check didn't exist.
func (p *Plum) Suspend(checkName string) *ScheduledCheck {
	if check, ok := p.Checks[checkName]; ok {
		slog.Info("Check suspended", "check", checkName)
		check.mu.Lock()
		check.Suspended = true
		check.mu.Unlock()
		return check
	}
	return nil
}

// Unsuspend sets the check with the given name to be resumed (i.e., it will run normally).
// Returns the modified check, or nil if the check didn't exist.
func (p *Plum) Unsuspend(checkName string) *ScheduledCheck {
	if check, ok := p.Checks[checkName]; ok {
		slog.Info("Check unsuspended", "check", checkName)
		check.mu.Lock()
		check.Suspended = false
		check.mu.Unlock()
		select {
		case p.wake <- struct{}{}:
		default:
		}
		return check
	}
	return nil
}

func (p *Plum) runCheck(ctx context.Context, c *ScheduledCheck) {
	start := time.Now()
	result := func() (res Result) {
		defer func() {
			if r := recover(); r != nil {
				res = FailingResult("PANIC: %v", r)
			}
		}()

		timeout := c.Config.Timeout
		if longRunning, ok := c.Check.(LongRunning); ok {
			timeout = longRunning.Timeout()
		}

		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		res = c.Check.Execute(checkCtx)
		return
	}()

	if ctx.Err() != nil {
		return
	}

	if result.Facts == nil {
		result.Facts = map[Fact]any{}
	}
	result.Facts[CheckTime] = time.Since(start)
	cleanText(&result)

	c.AddResult(&result)

	p.listenerMutex.RLock()
	listeners := make([]CheckListener, 0, len(p.checkListeners))
	for _, listener := range p.checkListeners {
		listeners = append(listeners, listener)
	}
	p.listenerMutex.RUnlock()

	for _, listener := range listeners {
		listener(c, result)
	}
}

// alertReservation is an alert's slot in each of its groups' limits.
type alertReservation struct {
	groups  []*Group
	time    time.Time
	warning string // empty unless this is the last alert allowed
}

func (r *alertReservation) release() {
	for _, group := range r.groups {
		group.releaseAlert(r.time)
	}
}

// reserveAlert takes a slot in every one of the groups, or if any of them are at their limit, takes none and returns
// nil and the name of the group that was.
func (p *Plum) reserveAlert(groupNames []string) (*alertReservation, string) {
	var groups []*Group
	for _, groupName := range groupNames {
		group, exists := p.Groups[groupName]
		if exists && !slices.Contains(groups, group) {
			groups = append(groups, group)
		}
	}

	p.alertLimitMutex.Lock()
	defer p.alertLimitMutex.Unlock()

	for _, group := range groups {
		if !group.canSendAlert() {
			return nil, group.Name
		}
	}

	reservation := &alertReservation{groups: groups, time: time.Now()}
	var warnings []string
	for _, group := range groups {
		if group.recordAlert(reservation.time) {
			warnings = append(warnings, fmt.Sprintf("[GROUP ALERT LIMIT REACHED: %s]", group.Name))
		}
	}

	if len(warnings) > 0 {
		reservation.warning = strings.Join(warnings, " ")
	}

	return reservation, ""
}

func (p *Plum) addAlerts(alerts []*config.Block) error {
	seen := make(map[string]config.Position)
	for i := range alerts {
		if first, ok := seen[alerts[i].Name]; ok {
			return fmt.Errorf(
				"alert defined multiple times: %s (at %s and %s)",
				alerts[i].Name,
				first,
				alerts[i].Position,
			)
		}
		seen[alerts[i].Name] = alerts[i].Position

		if err := p.addAlert(alerts[i]); err != nil {
			return fmt.Errorf("%s: %v", alerts[i].Position, err)
		}
	}

	return nil
}

func (p *Plum) addAlert(block *config.Block) error {
	pluginName, kind, ok := strings.Cut(block.Type, ".")
	if !ok {
		return fmt.Errorf("invalid alert type %q: expected <plugin>.<type>", block.Type)
	}

	plugin, err := p.plugin(pluginName)
	if err != nil {
		return err
	}

	alert := plugin.Alert(kind)
	if alert == nil {
		return fmt.Errorf("invalid alert %s in plugin %s", kind, pluginName)
	}

	if err := internal.DecodeSettings(&block.Settings, &alert); err != nil {
		return fmt.Errorf("error configuring alert %s: %v", block.Name, err)
	}

	if v, ok := alert.(Validator); ok {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("error configuring alert %s: %v", block.Name, err)
		}
	}

	p.Alerts[block.Name] = alert
	return nil
}

func (p *Plum) addGroups(groups []*config.Block) error {
	seen := make(map[string]config.Position)
	for i := range groups {
		if first, ok := seen[groups[i].Name]; ok {
			return fmt.Errorf(
				"group defined multiple times: %s (at %s and %s)",
				groups[i].Name,
				first,
				groups[i].Position,
			)
		}
		seen[groups[i].Name] = groups[i].Position

		if err := p.addGroup(groups[i]); err != nil {
			return fmt.Errorf("%s: %v", groups[i].Position, err)
		}
	}

	return nil
}

func (p *Plum) addGroup(block *config.Block) error {
	group := &Group{
		Name: block.Name,
	}

	// Extract defaults from settings if present
	if defaults, ok := block.Settings["defaults"].(map[string]any); ok {
		if err := internal.DecodeSettings(&defaults, &CheckSettings{}); err != nil {
			return fmt.Errorf("error configuring defaults for group %s: %v", block.Name, err)
		}
		for key := range defaults {
			if strings.EqualFold(key, "groups") {
				return fmt.Errorf(
					"error configuring defaults for group %s: groups can't be set in a group's defaults",
					block.Name,
				)
			}
		}
		group.defaults = defaults
		// Remove defaults from settings so it doesn't interfere with decoding other fields
		delete(block.Settings, "defaults")
	}

	// Decode the rest of the group settings
	if err := internal.DecodeSettings(&block.Settings, group); err != nil {
		return fmt.Errorf("error configuring group %s: %v", block.Name, err)
	}

	if group.AlertLimit < 0 {
		return fmt.Errorf("error configuring group %s: alert_limit can't be negative", block.Name)
	}

	if group.AlertLimit > 0 && group.AlertWindow <= 0 {
		return fmt.Errorf("error configuring group %s: alert_window must be set to use alert_limit", block.Name)
	}

	p.Groups[block.Name] = group
	return nil
}

// createCheck constructs a Check and CheckSettings by merging global defaults, group defaults, and check-specific
// settings
func (p *Plum) createCheck(checkBlock *config.Block, groups []string) (Check, CheckSettings, error) {
	// Create the check object
	pluginName, kind, ok := strings.Cut(checkBlock.Type, ".")
	if !ok {
		return nil, CheckSettings{}, fmt.Errorf("invalid check type %q: expected <plugin>.<type>", checkBlock.Type)
	}

	plugin, err := p.plugin(pluginName)
	if err != nil {
		return nil, CheckSettings{}, err
	}

	check := plugin.Check(kind)
	if check == nil {
		return nil, CheckSettings{}, fmt.Errorf("invalid check %s in plugin %s", kind, pluginName)
	}

	// Start with global defaults
	settings := p.checkDefaults.Copy()

	// Apply group defaults in order
	for _, groupName := range groups {
		if group := p.Groups[groupName]; group != nil && group.defaults != nil {
			if err := internal.DecodeSettings(&group.defaults, &settings); err != nil {
				return nil, CheckSettings{}, fmt.Errorf("error applying group defaults from %s: %v", groupName, err)
			}
		}
	}

	// Apply check-specific settings to both check and settings
	if err := internal.DecodeSettings(&checkBlock.Settings, &check, &settings); err != nil {
		return nil, CheckSettings{}, fmt.Errorf("error decoding check settings: %v", err)
	}

	return check, settings, nil
}

func (p *Plum) addChecks(checks []*config.Block) error {
	seen := make(map[string]config.Position)
	for i := range checks {
		if first, ok := seen[checks[i].Name]; ok {
			return fmt.Errorf(
				"check defined multiple times: %s (at %s and %s)",
				checks[i].Name,
				first,
				checks[i].Position,
			)
		}
		seen[checks[i].Name] = checks[i].Position

		if err := p.addCheck(checks[i]); err != nil {
			return fmt.Errorf("%s: error configuring check %s: %v", checks[i].Position, checks[i].Name, err)
		}
	}

	return nil
}

func (p *Plum) addCheck(block *config.Block) error {
	// First, get settings to extract groups for validation
	_, tempSettings, err := p.createCheck(block, nil)
	if err != nil {
		return err
	}

	// Validate that all referenced groups exist
	for _, groupName := range tempSettings.Groups {
		if _, ok := p.Groups[groupName]; !ok {
			return fmt.Errorf("no group named '%s'", groupName)
		}
	}

	// Now create final check with validated groups
	check, settings, err := p.createCheck(block, tempSettings.Groups)
	if err != nil {
		return err
	}

	if err := validatePositive("interval", settings.Interval); err != nil {
		return err
	}

	if err := validatePositive("timeout", settings.Timeout); err != nil {
		return err
	}

	if err := validateThreshold("good_threshold", settings.GoodThreshold); err != nil {
		return err
	}

	if err := validateThreshold("failing_threshold", settings.FailingThreshold); err != nil {
		return err
	}

	if err := validateLink(settings.Link); err != nil {
		return err
	}

	if v, ok := check.(Validator); ok {
		if err := v.Validate(); err != nil {
			return err
		}
	}

	for a := range settings.Alerts {
		if settings.Alerts[a] != "-" && len(p.AlertsMatching(settings.Alerts[a:a+1])) == 0 {
			return fmt.Errorf("no alerts match '%s'", settings.Alerts[a])
		}
	}

	p.Checks[block.Name] = &ScheduledCheck{
		Name:   block.Name,
		Type:   block.Type,
		Config: &settings,
		Check:  check,
	}
	return nil
}

func validatePositive(name string, value time.Duration) error {
	if value <= 0 {
		return fmt.Errorf("%s must be greater than zero, got %s", name, value)
	}
	return nil
}

func validateThreshold(name string, value int) error {
	if limit := len(ResultHistory{}); value < 1 || value > limit {
		return fmt.Errorf("%s must be between 1 and %d, got %d", name, limit, value)
	}
	return nil
}

// validateLink doesn't include the link in its errors, as it may contain credentials.
func validateLink(link string) error {
	if link == "" {
		return nil
	}

	u, err := url.Parse(expandLink(link, "name", "plugin.type"))
	if err != nil {
		return fmt.Errorf("invalid link: %w", internal.WithoutURL(err))
	}

	if u.Scheme == "" || u.Host == "" {
		return errors.New("invalid link: must be an absolute URL")
	}

	return nil
}

func expandLink(link, name, checkType string) string {
	return strings.NewReplacer("{name}", url.PathEscape(name), "{type}", checkType).Replace(link)
}

func (p *Plum) configurePlugins(blocks []*config.Block) error {
	seen := make(map[string]config.Position)
	for i := range blocks {
		name := blocks[i].Type
		if first, ok := seen[name]; ok {
			return fmt.Errorf("plugin defined multiple times: %s (at %s and %s)", name, first, blocks[i].Position)
		}
		seen[name] = blocks[i].Position

		plugin, ok := p.plugins[name]
		if ok && p.usedPlugins[name] {
			if err := internal.DecodeSettings(&blocks[i].Settings, &plugin); err != nil {
				return fmt.Errorf("%s: error configuring plugin %s: %v", blocks[i].Position, name, err)
			}
			continue
		}

		if ok {
			slog.Warn("Config for plugin ignored as it is not loaded", "plugin", name)
		} else {
			return fmt.Errorf("%s: unable to configure plugin %s: no such plugin", blocks[i].Position, name)
		}
	}

	for name := range p.usedPlugins {
		if v, ok := p.plugins[name].(Validator); ok {
			if err := v.Validate(); err != nil {
				return fmt.Errorf("error configuring plugin %s: %v", name, err)
			}
		}
	}

	return nil
}

func (p *Plum) plugin(name string) (Plugin, error) {
	plugin, ok := p.plugins[name]
	if ok {
		p.usedPlugins[name] = true
		return plugin, nil
	}

	return nil, fmt.Errorf("no plugin found with name %s", name)
}

func (p *Plum) processScheduledChecks(ctx context.Context) {
	for {
		select {
		case c := <-p.scheduled:
			p.runCheck(ctx, c)
			c.mu.Lock()
			c.Scheduled = false
			c.mu.Unlock()
		case <-ctx.Done():
			return
		}
	}
}

// updateStatus works out the check's new state from its history and raises any alerts. The check's lock isn't held
// while alerts are sent, as they can be slow.
func (p *Plum) updateStatus(c *ScheduledCheck, _ Result) {
	c.mu.Lock()
	lastResult := c.History[0]
	oldState := c.State
	newState := c.History.State(
		map[CheckState]int{
			StateFailing: c.Config.FailingThreshold,
			StateGood:    c.Config.GoodThreshold,
		},
	)

	var alert, reminder bool
	if newState != oldState {
		c.State = newState
		c.reported = false
		alert = c.Settled || newState == StateFailing
		c.Settled = true
	} else {
		reminderDue := c.Config.Reminder > 0 && time.Since(c.LastAlertTime) >= c.Config.Reminder
		reminder = newState == StateFailing && c.Settled && reminderDue
	}
	c.mu.Unlock()

	if alert || reminder {
		p.raiseAlerts(c, lastResult, oldState, newState, reminder)
	}
}

func (p *Plum) logCheck(c *ScheduledCheck, result Result) {
	slog.Debug(
		"Check executed",
		slog.String("check", c.Name),
		slog.Any("duration", result.Facts[CheckTime]),
		slog.Any("state", result.State),
		slog.String("detail", result.Detail),
	)
}

func (p *Plum) raiseAlerts(c *ScheduledCheck, lastResult *Result, previousState, newState CheckState, isReminder bool) {
	message, missing := expandMessage(c.Config.Message, messageValues(c, lastResult))
	if len(missing) > 0 {
		slog.Warn("Not using check's message as it has placeholders with no value", "check", c.Name, "missing", missing)
	}

	details := AlertDetails{
		Name:          c.Name,
		Config:        redact(c.Check),
		Type:          c.Type,
		LastResult:    lastResult,
		PreviousState: previousState,
		NewState:      newState,
		IsReminder:    isReminder,
		Link:          expandLink(c.Config.Link, c.Name, c.Type),
		Message:       message,
	}

	description := details.Message
	if description == "" {
		description = lastResult.Detail
	}
	hasDetail := len(description) > 0
	switch {
	case isReminder && hasDetail:
		details.Text = fmt.Sprintf("Check '%s' is still %s (%s).", details.Name, details.NewState, description)
	case isReminder:
		details.Text = fmt.Sprintf("Check '%s' is still %s.", details.Name, details.NewState)
	case hasDetail:
		details.Text = fmt.Sprintf(
			"Check '%s' is now %s (%s), was %s.",
			details.Name,
			details.NewState,
			description,
			details.PreviousState,
		)
	default:
		details.Text = fmt.Sprintf(
			"Check '%s' is now %s, was %s.",
			details.Name,
			details.NewState,
			details.PreviousState,
		)
	}

	alerts := p.AlertsMatching(c.Config.Alerts)
	var reservation *alertReservation
	if len(alerts) > 0 {
		var suppressingGroup string
		reservation, suppressingGroup = p.reserveAlert(c.Config.Groups)
		if reservation == nil {
			slog.Info("Alert suppressed due to group limit", "check", c.Name, "group", suppressingGroup)
			c.mu.Lock()
			// If the failure hasn't been reported yet, the reminder stays due so that it's reported as soon as possible.
			if isReminder && c.reported {
				c.LastAlertTime = c.LastRun
			}
			c.mu.Unlock()
			return
		}
		if reservation.warning != "" {
			details.Warning = reservation.warning
			details.Text += " " + reservation.warning
		}
	}

	slog.Info("Raising alerts", "check", c.Name, "matched", len(alerts), "alerts", c.Config.Alerts)
	sent := false
	for n := range alerts {
		if err := alerts[n].Send(details); err != nil {
			slog.Error("Unable to send alert", "check", c.Name, "error", err)
		} else {
			sent = true
		}
	}
	if reservation != nil && !sent {
		reservation.release()
	}

	c.mu.Lock()
	// Timed from the run, like the next run is, so that time spent sending doesn't push the next reminder back a run.
	c.LastAlertTime = c.LastRun
	c.reported = c.reported || sent
	c.mu.Unlock()
}

var placeholderRegex = regexp.MustCompile(`\{([^{}\s]+)}`)

// expandMessage returns an empty string and the missing names if any of the placeholders have no value, so a partial
// message is never sent.
func expandMessage(message string, values map[string]any) (string, []string) {
	var missing []string
	res := placeholderRegex.ReplaceAllStringFunc(
		message,
		func(placeholder string) string {
			name := placeholder[1 : len(placeholder)-1]
			value, ok := values[name]
			if !ok {
				missing = append(missing, name)
				return ""
			}
			return formatValue(value)
		},
	)
	if len(missing) > 0 {
		return "", missing
	}
	return res, nil
}

// messageValues gives facts without the package part of their names. Settings are prefixed, as some share a name with a
// fact.
func messageValues(c *ScheduledCheck, result *Result) map[string]any {
	values := make(map[string]any)
	for _, fact := range slices.Sorted(maps.Keys(result.Facts)) {
		_, name, _ := strings.Cut(string(fact), "#")
		values[name] = result.Facts[fact]
	}

	for _, settings := range []any{c.Config, redact(c.Check)} {
		for name, value := range internal.FlattenSettings(settings) {
			values["setting."+name] = value
		}
	}

	values["name"] = c.Name
	values["type"] = c.Type
	if result.Detail != "" {
		values["detail"] = result.Detail
	}
	return values
}

func formatValue(value any) string {
	switch v := value.(type) {
	case time.Duration:
		return roundDuration(v).String()
	case float64:
		return formatFloat(v)
	case []string:
		return strings.Join(v, ", ")
	case []int:
		return strings.Trim(strings.ReplaceAll(fmt.Sprint(v), " ", ", "), "[]")
	default:
		return fmt.Sprint(v)
	}
}

func roundDuration(d time.Duration) time.Duration {
	switch abs := d.Abs(); {
	case abs >= time.Minute:
		return d.Round(time.Second)
	case abs >= time.Second:
		return d.Round(10 * time.Millisecond)
	case abs >= time.Millisecond:
		return d.Round(10 * time.Microsecond)
	default:
		return d
	}
}

func formatFloat(f float64) string {
	switch abs := math.Abs(f); {
	case abs < 1:
		return strconv.FormatFloat(f, 'g', 3, 64)
	case abs < 1e15:
		return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(f, 'f', 2, 64), "0"), ".")
	default:
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
}

// regexpForWildcards converts a set of names containing '*' characters as wildcards into a single regex that will
// match any of them.
//
// e.g. ["foo_*", "*+bar"] becomes /^(?:foo_.*|.*\+bar)$/
func regexpForWildcards(names []string) *regexp.Regexp {
	pattern := strings.Builder{}
	pattern.WriteString("^(?:")

	for i := range names {
		if i > 0 {
			pattern.WriteString("|")
		}
		parts := strings.Split(names[i], "*")
		for n := range parts {
			if n > 0 {
				pattern.WriteString(".*")
			}
			pattern.WriteString(regexp.QuoteMeta(parts[n]))
		}
	}

	pattern.WriteString(")$")
	re, _ := regexp.Compile(pattern.String())
	return re
}

type ScheduledCheck struct {
	Name   string
	Type   string
	Config *CheckSettings
	Check  Check

	mu            sync.Mutex // guards the fields below
	LastRun       time.Time
	LastAlertTime time.Time
	Scheduled     bool
	Settled       bool
	State         CheckState
	Suspended     bool
	History       ResultHistory
	reported      bool // whether any alert has been sent for the current state; not kept across restarts
}

func (c *ScheduledCheck) Remaining() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remaining()
}

func (c *ScheduledCheck) AddResult(result *Result) ResultHistory {
	c.mu.Lock()
	defer c.mu.Unlock()
	copy(c.History[1:], c.History[:len(c.History)-1])
	c.History[0] = result
	c.LastRun = time.Now()
	return c.History
}

func (c *ScheduledCheck) LastResult() *Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.History[0]
}

func (c *ScheduledCheck) remaining() time.Duration {
	if c.Scheduled {
		return c.Config.Interval
	}
	return time.Until(c.LastRun.Add(c.Config.Interval))
}

type ResultHistory [10]*Result

func (h ResultHistory) State(thresholds map[CheckState]int) CheckState {
	var (
		count = 0
		last  = StateIndeterminate
	)

	for i := range h {
		r := h[i]
		if r != nil {
			if r.State != last {
				count = 0
				last = r.State
			}

			count++
			if count == thresholds[last] {
				return last
			}
		}
	}

	return StateIndeterminate
}

const shutdownTimeout = 5 * time.Second

// ValidateConfig loads the config the same way Run does, without restoring state, starting plugins or running checks.
func ValidateConfig(plugins map[string]Plugin, configPath string) error {
	p := NewPlum()
	p.RegisterPlugins(plugins)

	if err := p.ReadConfig(configPath); err != nil {
		return fmt.Errorf("unable to read config: %w", err)
	}
	return nil
}

// Run creates a new instance of Plum, registers plugins and loads configuration, and starts the main loop. It blocks
// until a value is received on signals, then saves state and cleans up. An error is returned if goplum couldn't start.
// It is expected that flag.Parse has been called prior to calling this method.
func Run(plugins map[string]Plugin, configPath, tombStonePath string, signals <-chan os.Signal) error {
	if *runners < 1 {
		return fmt.Errorf("runners must be at least 1, got %d", *runners)
	}

	p := NewPlum()
	p.RegisterPlugins(plugins)

	if err := p.ReadConfig(configPath); err != nil {
		return fmt.Errorf("unable to read config: %w", err)
	}

	if err := p.RestoreState(tombStonePath); err != nil {
		slog.Warn("Unable to restore state from tombstone", "error", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pluginsStopped, err := p.StartPlugins(ctx)
	if err != nil {
		return err
	}

	api := NewGrpcServer(p)
	if err := api.Start(); err != nil {
		return err
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		p.Run(ctx)
	}()

	<-signals

	api.Stop()
	cancel()

	timeout := time.After(shutdownTimeout)
	select {
	case <-stopped:
	case <-timeout:
		slog.Warn("Timed out waiting for running checks and alerts to finish")
	}
	select {
	case <-pluginsStopped:
	case <-timeout:
		slog.Warn("Timed out waiting for plugins to stop")
	}

	if err := p.SaveState(tombStonePath); err != nil {
		slog.Error("Unable to save state to tombstone", "error", err)
	}

	return nil
}
