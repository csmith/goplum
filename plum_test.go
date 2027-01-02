package goplum_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"chameth.com/goplum"
	"chameth.com/goplum/plugins/debug"
	"chameth.com/goplum/plugins/exec"
	"chameth.com/goplum/plugins/heartbeat"
	"chameth.com/goplum/plugins/http"
	"chameth.com/goplum/plugins/prometheus"
	"chameth.com/goplum/plugins/snmp"
	"github.com/sebdah/goldie/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var plugins = map[string]goplum.Plugin{
	"http":  http.Plugin{},
	"debug": debug.Plugin{},
}

func TestReadConfig_GoldenData(t *testing.T) {
	tests := []string{
		"defaults",
		"duplicate-alert",
		"duplicate-check",
		"duplicate-group",
		"unknown-alert",
		"unknown-check",
		"unknown-field",
		"unknown-plugin",
		"unknown-group",
		"unrecognised-alert-multiple",
		"unrecognised-alert-single",
		"unrecognised-alert-wildcard",
		"validation-error",
		"valid-group",
		"group-defaults-inheritance",
		"multiple-groups-inheritance",
		"groups-in-defaults",
		"http-get-keys",
		"invalid-group-in-defaults",
	}
	gold := goldie.New(t)

	for i := range tests {
		t.Run(
			tests[i],
			func(t *testing.T) {
				plum := goplum.NewPlum()

				plum.RegisterPlugins(plugins)
				err := plum.ReadConfig(path.Join("testdata", tests[i]+".conf"))

				var actual any
				if err == nil {
					actual = plum
				} else {
					actual = err.Error()
				}

				gold.AssertJson(t, tests[i], actual)
			},
		)
	}
}

func TestReadConfig_RejectsDuplicatePluginBlocks(t *testing.T) {
	configPath := path.Join(t.TempDir(), "goplum.conf")
	require.NoError(
		t,
		os.WriteFile(
			configPath,
			[]byte(
				`plugin http {
}

check http.get "example" {
  url = "https://example.com/"
  alerts = ["-"]
}

plugin http {
}
`,
			),
			0600,
		),
	)

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	err := plum.ReadConfig(configPath)

	require.Error(t, err)
	assert.Equal(t, "plugin defined multiple times: http (at "+configPath+":1 and "+configPath+":9)", err.Error())
}

func TestReadConfig_RejectsDuplicateBlocksForUnloadedPlugin(t *testing.T) {
	configPath := path.Join(t.TempDir(), "goplum.conf")
	require.NoError(t, os.WriteFile(configPath, []byte("plugin debug {}\nplugin debug {}\n"), 0600))

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	err := plum.ReadConfig(configPath)

	require.Error(t, err)
	assert.Equal(t, "plugin defined multiple times: debug (at "+configPath+":1 and "+configPath+":2)", err.Error())
}

func TestReadConfig_ResolvesReferencesAcrossIncludedFiles(t *testing.T) {
	dir := t.TempDir()
	writeConfig(
		t,
		dir,
		"goplum.conf",
		`defaults {
  alerts = ["shared"]
  groups = ["web"]
}

check debug.random "main" {}

include "conf.d/*.conf"
`,
	)
	writeConfig(
		t,
		dir,
		"conf.d/a.conf",
		`check debug.random "included" {
  alerts = ["late"]
}
`,
	)
	writeConfig(
		t,
		dir,
		"conf.d/b.conf",
		`alert debug.sysout "shared" {}
alert debug.sysout "late" {}

group "web" {
  defaults {
    interval = 2m
  }
}
`,
	)

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	require.NoError(t, plum.ReadConfig(filepath.Join(dir, "goplum.conf")))

	require.Contains(t, plum.Checks, "main")
	assert.Equal(t, []string{"shared"}, plum.Checks["main"].Config.Alerts)
	assert.Equal(t, 2*time.Minute, plum.Checks["main"].Config.Interval)
	require.Contains(t, plum.Checks, "included")
	assert.Equal(t, []string{"late"}, plum.Checks["included"].Config.Alerts)
	assert.Equal(t, 2*time.Minute, plum.Checks["included"].Config.Interval)
}

func TestReadConfig_NamesBothFilesForDuplicatesAcrossIncludes(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "goplum.conf", "include \"*.inc\"\n\ncheck debug.random \"dup\" {\n  alerts = [\"-\"]\n}\n")
	writeConfig(t, dir, "checks.inc", "\ncheck debug.random \"dup\" {\n  alerts = [\"-\"]\n}\n")

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

	require.Error(t, err)
	assert.Equal(
		t,
		"check defined multiple times: dup (at "+filepath.Join(dir, "goplum.conf")+":3 and "+
			filepath.Join(dir, "checks.inc")+":2)",
		err.Error(),
	)
}

func TestReadConfig_NamesIncludedFileInConfigurationErrors(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "goplum.conf", "include \"checks.inc\"\n")
	writeConfig(t, dir, "checks.inc", "\n\ncheck debug.random \"c\" {\n  bazinga = 1\n}\n")

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

	require.Error(t, err)
	assert.True(
		t,
		strings.HasPrefix(err.Error(), filepath.Join(dir, "checks.inc")+":3: error configuring check c:"),
		err.Error(),
	)
}

func writeConfig(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0700))
	require.NoError(t, os.WriteFile(p, []byte(content), 0600))
}

type recordingAlert struct {
	details []goplum.AlertDetails
}

func (r *recordingAlert) Send(details goplum.AlertDetails) error {
	r.details = append(r.details, details)
	return nil
}

func TestRaiseAlerts_RedactsSecretsFromCheckConfig(t *testing.T) {
	tests := map[string]goplum.Check{
		"http.get": http.GetCheck{
			BaseCheck: http.BaseCheck{
				Url:  "https://user:secret-value@example.com/",
				Auth: http.Credentials{Username: "user", Password: "secret-value"},
			},
		},
		"http.healthcheck": http.HealthCheck{
			BaseCheck: http.BaseCheck{
				Url:  "https://user:secret-value@example.com/",
				Auth: http.Credentials{Username: "user", Password: "secret-value"},
			},
		},
		"snmp.string": snmp.StringCheck{
			BaseCheck: snmp.BaseCheck{Agent: "192.0.2.1", Community: "secret-value"},
		},
		"snmp.int": snmp.IntCheck{
			BaseCheck: snmp.BaseCheck{Agent: "192.0.2.1", Community: "secret-value"},
		},
		"exec.command": exec.CommandCheck{
			Name:      "/usr/bin/check",
			Arguments: []string{"--token", "secret-value"},
		},
		"heartbeat.received": &heartbeat.ReceivedCheck{ID: "secret-value"},
	}

	for name, check := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				alert := &recordingAlert{}
				plum := goplum.NewPlum()
				plum.Alerts["test"] = alert

				scheduled := &goplum.ScheduledCheck{
					Name: "test",
					Type: name,
					Config: &goplum.CheckSettings{
						Alerts: []string{"*"},
					},
					Check: check,
					State: goplum.StateFailing,
				}
				scheduled.AddResult(&goplum.Result{State: goplum.StateFailing})
				plum.RaiseAlerts(scheduled, goplum.StateGood)

				require.Len(t, alert.details, 1)
				b, err := json.Marshal(alert.details[0])
				require.NoError(t, err)
				assert.NotContains(t, string(b), "secret-value")
				assert.Contains(t, string(b), "[redacted]")

				original, err := json.Marshal(check)
				require.NoError(t, err)
				assert.Contains(t, string(original), "secret-value")
			},
		)
	}
}

func TestRaiseAlerts_OmitsPluginSettings(t *testing.T) {
	plugin := &prometheus.Plugin{
		Url:         "https://user:secret-value@example.com/",
		BearerToken: "secret-value",
		Headers:     []string{"X-Scope-OrgID: secret-value"},
	}
	check := plugin.Check("query")

	alert := &recordingAlert{}
	plum := goplum.NewPlum()
	plum.Alerts["test"] = alert

	scheduled := &goplum.ScheduledCheck{
		Name: "test",
		Type: "prometheus.query",
		Config: &goplum.CheckSettings{
			Alerts: []string{"*"},
		},
		Check: check,
		State: goplum.StateFailing,
	}
	scheduled.AddResult(&goplum.Result{State: goplum.StateFailing})
	plum.RaiseAlerts(scheduled, goplum.StateGood)

	require.Len(t, alert.details, 1)
	b, err := json.Marshal(alert.details[0])
	require.NoError(t, err)
	assert.NotContains(t, string(b), "secret-value")
}

type namedAlert string

func (namedAlert) Send(goplum.AlertDetails) error { return nil }

func TestAlertsMatching_MultipleNamesMatchWholeNames(t *testing.T) {
	plum := goplum.NewPlum()
	for _, name := range []string{
		"pager", "pager-dev", "slack", "public-slack-channel", "slack-public",
		"email", "oldemail", "team-sms", "team-sms-backup",
	} {
		plum.Alerts[name] = namedAlert(name)
	}

	alerts := plum.AlertsMatching([]string{"pager", "slack", "email", "team-*s"})
	matched := make([]string, 0, len(alerts))
	for _, a := range alerts {
		matched = append(matched, string(a.(namedAlert)))
	}

	assert.ElementsMatch(t, []string{"pager", "slack", "email", "team-sms"}, matched)
}

func TestRaiseAlerts_DashSendsNoAlerts(t *testing.T) {
	const alerts = "alert debug.sysout \"-\" {}\n\nalert debug.sysout \"pager\" {}\n\n"
	const check = "check debug.random \"c\" {\n  percent_good = 0\n  failing_threshold = 1\n  %s\n}\n"

	tests := map[string]struct {
		config   string
		expected []string
	}{
		"wildcard matches every alert": {
			config:   fmt.Sprintf(check, ""),
			expected: []string{"-", "pager"},
		},
		"check overrides built-in defaults": {
			config: fmt.Sprintf(check, `alerts = ["-"]`),
		},
		"check overrides configured defaults": {
			config: "defaults {\n  alerts = [\"pager\"]\n}\n\n" + fmt.Sprintf(check, `alerts = ["-"]`),
		},
		"group defaults": {
			config: "group \"quiet\" {\n  defaults {\n    alerts = [\"-\"]\n  }\n}\n\n" +
				fmt.Sprintf(check, `groups = ["quiet"]`),
		},
		"alongside other names": {
			config:   fmt.Sprintf(check, `alerts = ["-", "pager"]`),
			expected: []string{"pager"},
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				plum := loadConfig(t, alerts+tt.config)
				recorders := map[string]*recordingAlert{}
				for alertName := range plum.Alerts {
					recorders[alertName] = &recordingAlert{}
					plum.Alerts[alertName] = recorders[alertName]
				}

				plum.RunCheck(plum.Checks["c"])

				var alerted []string
				for alertName, recorder := range recorders {
					if len(recorder.details) > 0 {
						alerted = append(alerted, alertName)
					}
				}
				assert.ElementsMatch(t, tt.expected, alerted)
			},
		)
	}
}

func TestRaiseAlerts_DashDoesNotUseGroupAlertLimit(t *testing.T) {
	plum := loadConfig(
		t,
		`alert debug.sysout "pager" {}

group "g" {
  alert_limit = 1
  alert_window = 1h
}

check debug.random "silent" {
  percent_good = 0
  failing_threshold = 1
  groups = ["g"]
  alerts = ["-"]
}

check debug.random "loud" {
  percent_good = 0
  failing_threshold = 1
  groups = ["g"]
}
`,
	)
	alert := &recordingAlert{}
	plum.Alerts["pager"] = alert

	plum.RunCheck(plum.Checks["silent"])
	plum.RunCheck(plum.Checks["loud"])

	require.Len(t, alert.details, 1)
	assert.Equal(t, "loud", alert.details[0].Name)
	assert.Equal(t, "[GROUP ALERT LIMIT REACHED: g]", alert.details[0].Warning)
	assert.True(t, strings.HasSuffix(alert.details[0].Text, " "+alert.details[0].Warning))
}

func TestScheduledCheck_AddResult_ReachesThresholdOfFullHistory(t *testing.T) {
	check := &goplum.ScheduledCheck{}
	thresholds := map[goplum.CheckState]int{goplum.StateGood: 10, goplum.StateFailing: 10}

	for range 9 {
		check.AddResult(&goplum.Result{State: goplum.StateGood})
	}
	assert.Equal(t, goplum.StateIndeterminate, check.History.State(thresholds))

	history := check.AddResult(&goplum.Result{State: goplum.StateGood})
	assert.Equal(t, goplum.StateGood, history.State(thresholds))
}

func TestReadConfig_RejectsTypeWithoutPluginPrefix(t *testing.T) {
	tests := map[string]struct {
		config   string
		expected string
	}{
		"alert": {
			config:   "alert debug \"x\" {}\n",
			expected: `invalid alert type "debug": expected <plugin>.<type>`,
		},
		"check": {
			config:   "check debug \"x\" {\n  alerts = [\"-\"]\n}\n",
			expected: `error configuring check x: invalid check type "debug": expected <plugin>.<type>`,
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				writeConfig(t, dir, "goplum.conf", tt.config)
				configPath := filepath.Join(dir, "goplum.conf")

				plum := goplum.NewPlum()
				plum.RegisterPlugins(plugins)
				err := plum.ReadConfig(configPath)

				require.Error(t, err)
				assert.Equal(t, configPath+":1: "+tt.expected, err.Error())
			},
		)
	}
}

func TestReadConfig_ValidatesThresholds(t *testing.T) {
	tests := map[string]struct {
		config string
		errMsg string
	}{
		"lowest allowed": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  good_threshold = 1\n  failing_threshold = 1\n}\n",
		},
		"highest allowed": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  good_threshold = 10\n  failing_threshold = 10\n}\n",
		},
		"good zero": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  good_threshold = 0\n}\n",
			errMsg: "good_threshold must be between 1 and 10, got 0",
		},
		"good too high": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  good_threshold = 11\n}\n",
			errMsg: "good_threshold must be between 1 and 10, got 11",
		},
		"failing zero": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  failing_threshold = 0\n}\n",
			errMsg: "failing_threshold must be between 1 and 10, got 0",
		},
		"failing too high": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  failing_threshold = 11\n}\n",
			errMsg: "failing_threshold must be between 1 and 10, got 11",
		},
		"inherited from defaults": {
			config: "defaults {\n  good_threshold = 11\n}\n\ncheck debug.random \"c\" {\n  alerts = [\"-\"]\n}\n",
			errMsg: "good_threshold must be between 1 and 10, got 11",
		},
		"inherited from group": {
			config: "group \"g\" {\n  defaults {\n    failing_threshold = 11\n  }\n}\n\n" +
				"check debug.random \"c\" {\n  alerts = [\"-\"]\n  groups = [\"g\"]\n}\n",
			errMsg: "failing_threshold must be between 1 and 10, got 11",
		},
		"overridden by check": {
			config: "defaults {\n  good_threshold = 11\n}\n\n" +
				"check debug.random \"c\" {\n  alerts = [\"-\"]\n  good_threshold = 3\n}\n",
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				writeConfig(t, dir, "goplum.conf", tt.config)

				plum := goplum.NewPlum()
				plum.RegisterPlugins(plugins)
				err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

				if tt.errMsg == "" {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, tt.errMsg)
				}
			},
		)
	}
}

func TestReadConfig_ValidatesIntervalAndTimeout(t *testing.T) {
	tests := map[string]struct {
		config string
		errMsg string
	}{
		"positive": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  interval = 1ms\n  timeout = 1ms\n}\n",
		},
		"zero interval": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  interval = 0s\n}\n",
			errMsg: "interval must be greater than zero, got 0s",
		},
		"zero timeout": {
			config: "check debug.random \"c\" {\n  alerts = [\"-\"]\n  timeout = 0s\n}\n",
			errMsg: "timeout must be greater than zero, got 0s",
		},
		"inherited from defaults": {
			config: "defaults {\n  interval = 0s\n}\n\ncheck debug.random \"c\" {\n  alerts = [\"-\"]\n}\n",
			errMsg: "interval must be greater than zero, got 0s",
		},
		"inherited from group": {
			config: "group \"g\" {\n  defaults {\n    timeout = 0s\n  }\n}\n\n" +
				"check debug.random \"c\" {\n  alerts = [\"-\"]\n  groups = [\"g\"]\n}\n",
			errMsg: "timeout must be greater than zero, got 0s",
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				writeConfig(t, dir, "goplum.conf", tt.config)

				plum := goplum.NewPlum()
				plum.RegisterPlugins(plugins)
				err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

				if tt.errMsg == "" {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, tt.errMsg)
				}
			},
		)
	}
}

func TestReadConfig_ValidatesGroupAlertWindow(t *testing.T) {
	tests := map[string]struct {
		settings string
		valid    bool
	}{
		"limit with window":      {"alert_limit = 2\n alert_window = 10m", true},
		"limit without window":   {"alert_limit = 2", false},
		"limit with no window":   {"alert_limit = 2\n alert_window = 0", false},
		"no limit":               {"", true},
		"disabled limit":         {"alert_limit = 0", true},
		"window without a limit": {"alert_window = 10m", true},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				writeConfig(t, dir, "goplum.conf", "group \"web\" {\n"+tt.settings+"\n}\n")
				err := goplum.NewPlum().ReadConfig(filepath.Join(dir, "goplum.conf"))
				if tt.valid {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "group web: alert_window must be set to use alert_limit")
				}
			},
		)
	}
}

func TestRun_RejectsTooFewRunners(t *testing.T) {
	require.NoError(t, flag.Set("runners", "0"))
	defer func() { require.NoError(t, flag.Set("runners", "4")) }()

	err := goplum.Run(nil, "missing.conf", "", nil)
	require.EqualError(t, err, "runners must be at least 1, got 0")
}

func TestReadConfig_RejectsGroupsInGroupDefaults(t *testing.T) {
	tests := map[string]string{
		"unknown group": `groups = ["nope"]`,
		"known group":   `groups = ["g"]`,
		"empty list":    `groups = []`,
		"capitalised":   `Groups = ["g"]`,
	}

	for name, setting := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				writeConfig(t, dir, "goplum.conf", "group \"g\" {\n  defaults {\n    "+setting+"\n  }\n}\n")

				plum := goplum.NewPlum()
				plum.RegisterPlugins(plugins)
				err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

				assert.ErrorContains(t, err, "groups can't be set in a group's defaults")
			},
		)
	}
}

func TestReadConfig_CheckOverrideDoesNotChangeGroupDefaults(t *testing.T) {
	plum := loadConfig(
		t,
		`alert debug.sysout "x" {}
alert debug.sysout "y" {}
alert debug.sysout "z" {}

group "g" {
  defaults {
    alerts = ["x", "y"]
  }
}

check debug.random "a" {
  groups = ["g"]
  alerts = ["z"]
}

check debug.random "b" {
  groups = ["g"]
}
`,
	)

	assert.Equal(t, []string{"z"}, plum.Checks["a"].Config.Alerts)
	assert.Equal(t, []string{"x", "y"}, plum.Checks["b"].Config.Alerts)
}

func TestReadConfig_GroupDefaultsCanSetZeroValues(t *testing.T) {
	plum := loadConfig(
		t,
		`defaults {
  alerts = ["-"]
  reminder = 1h
  link = "https://example.com/defaults"
}

group "quiet" {
  defaults {
    reminder = 0s
    link = ""
  }
}

group "loud" {
  defaults {
    reminder = 5m
  }
}

check debug.random "quiet" {
  groups = ["quiet"]
}

check debug.random "loud-then-quiet" {
  groups = ["loud", "quiet"]
}
`,
	)

	for _, name := range []string{"quiet", "loud-then-quiet"} {
		assert.Zero(t, plum.Checks[name].Config.Reminder, name)
		assert.Empty(t, plum.Checks[name].Config.Link, name)
	}
}

func TestReadConfig_PlainZeroDisablesReminders(t *testing.T) {
	plum := loadConfig(
		t,
		`defaults {
  alerts = ["-"]
  reminder = 1h
}

check debug.random "a" {
  reminder = 0
}
`,
	)

	assert.Zero(t, plum.Checks["a"].Config.Reminder)
}

func TestReadConfig_ValidatesUnusedGroupDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "goplum.conf", "group \"g\" {\n  defaults {\n    interval = \"soon\"\n  }\n}\n")

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

	assert.ErrorContains(t, err, "error configuring defaults for group g")
}

type fixedCheck struct {
	state goplum.CheckState
}

func (f *fixedCheck) Execute(context.Context) goplum.Result {
	return goplum.Result{State: f.state, Detail: "fixed detail"}
}

func newSettlingCheck(
	state goplum.CheckState,
	reminder time.Duration,
) (*goplum.Plum, *goplum.ScheduledCheck, *fixedCheck, *recordingAlert) {
	alert := &recordingAlert{}
	plum := goplum.NewPlum()
	plum.Alerts["test"] = alert

	check := &fixedCheck{state: state}
	return plum, &goplum.ScheduledCheck{
		Name:  "test",
		Type:  "test.fixed",
		Check: check,
		Config: &goplum.CheckSettings{
			Alerts:           []string{"*"},
			Timeout:          time.Second,
			Reminder:         reminder,
			GoodThreshold:    2,
			FailingThreshold: 2,
		},
	}, check, alert
}

func TestUpdateStatus_AlertsWhenFirstSettlingAsFailing(t *testing.T) {
	plum, scheduled, _, alert := newSettlingCheck(goplum.StateFailing, time.Hour)

	plum.RunCheck(scheduled)
	assert.Empty(t, alert.details)

	plum.RunCheck(scheduled)
	require.Len(t, alert.details, 1)
	assert.False(t, alert.details[0].IsReminder)
	assert.Equal(t, goplum.StateIndeterminate, alert.details[0].PreviousState)
	assert.Equal(t, goplum.StateFailing, alert.details[0].NewState)
	assert.Equal(t, "Check 'test' is now failing (fixed detail), was indeterminate.", alert.details[0].Text)

	plum.RunCheck(scheduled)
	assert.Len(t, alert.details, 1)
}

func TestUpdateStatus_RemindsOnceReminderIntervalPassesAfterSettling(t *testing.T) {
	plum, scheduled, _, alert := newSettlingCheck(goplum.StateFailing, time.Hour)

	plum.RunCheck(scheduled)
	plum.RunCheck(scheduled)
	require.Len(t, alert.details, 1)

	scheduled.LastAlertTime = time.Now().Add(-2 * time.Hour)
	plum.RunCheck(scheduled)

	require.Len(t, alert.details, 2)
	assert.True(t, alert.details[1].IsReminder)
}

func TestUpdateStatus_AlertsOnSettlingWithRemindersDisabled(t *testing.T) {
	plum, scheduled, _, alert := newSettlingCheck(goplum.StateFailing, 0)

	plum.RunCheck(scheduled)
	plum.RunCheck(scheduled)
	require.Len(t, alert.details, 1)
	assert.False(t, alert.details[0].IsReminder)

	scheduled.LastAlertTime = time.Now().Add(-2 * time.Hour)
	plum.RunCheck(scheduled)
	assert.Len(t, alert.details, 1)
}

func TestUpdateStatus_SettlesSilentlyAsGood(t *testing.T) {
	plum, scheduled, check, alert := newSettlingCheck(goplum.StateGood, time.Hour)

	plum.RunCheck(scheduled)
	plum.RunCheck(scheduled)
	assert.True(t, scheduled.Settled)
	assert.Empty(t, alert.details)

	check.state = goplum.StateFailing
	plum.RunCheck(scheduled)
	assert.Empty(t, alert.details)

	plum.RunCheck(scheduled)
	require.Len(t, alert.details, 1)
	assert.False(t, alert.details[0].IsReminder)
	assert.Equal(t, goplum.StateGood, alert.details[0].PreviousState)
	assert.Equal(t, goplum.StateFailing, alert.details[0].NewState)
}

type slowCheck struct {
	fixedCheck
}

func (s *slowCheck) Execute(ctx context.Context) goplum.Result {
	time.Sleep(100 * time.Millisecond)
	return s.fixedCheck.Execute(ctx)
}

type slowAlert struct {
	sent []time.Time
}

func (s *slowAlert) Send(goplum.AlertDetails) error {
	s.sent = append(s.sent, time.Now())
	time.Sleep(2 * time.Second)
	return nil
}

func TestRun_SlowAlertsDoNotDelayReminders(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			plum, scheduled, _, _ := newSettlingCheck(goplum.StateFailing, 5*time.Minute)
			scheduled.Config.Interval = time.Minute
			scheduled.Check = &slowCheck{
				fixedCheck{state: goplum.StateFailing},
			}
			alert := &slowAlert{}
			plum.Alerts["test"] = alert
			plum.Checks["test"] = scheduled

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
			defer cancel()
			plum.Run(ctx)

			require.Len(t, alert.sent, 3)
			for i := range 2 {
				assert.Less(t, alert.sent[i+1].Sub(alert.sent[i]), 6*time.Minute)
			}
		},
	)
}

type failingAlert struct {
	recordingAlert
	err error
}

func (f *failingAlert) Send(details goplum.AlertDetails) error {
	_ = f.recordingAlert.Send(details)
	return f.err
}

// newLimitedCheck returns a check that's reminded about every 5 minutes, in a group limited to 1 alert every 12
// minutes, and a function that runs a check then waits a minute.
func newLimitedCheck(alert goplum.Alert) (*goplum.Plum, *goplum.ScheduledCheck, func(*goplum.ScheduledCheck)) {
	plum, scheduled, _, _ := newSettlingCheck(goplum.StateFailing, 5*time.Minute)
	scheduled.Config.FailingThreshold = 1
	scheduled.Config.GoodThreshold = 1
	scheduled.Config.Groups = []string{"g"}
	plum.Alerts["test"] = alert
	plum.Groups["g"] = &goplum.Group{Name: "g", AlertLimit: 1, AlertWindow: 12 * time.Minute}
	return plum, scheduled, func(c *goplum.ScheduledCheck) {
		plum.RunCheck(c)
		time.Sleep(time.Minute)
	}
}

func otherFailingCheck(scheduled *goplum.ScheduledCheck) *goplum.ScheduledCheck {
	return &goplum.ScheduledCheck{Name: "other", Check: scheduled.Check, Config: scheduled.Config}
}

func TestRaiseAlerts_SuppressedReminderWaitsForNextInterval(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			alert := &recordingAlert{}
			_, scheduled, run := newLimitedCheck(alert)
			start := time.Now()

			run(scheduled)
			for range 5 {
				run(scheduled)
			}
			require.Len(t, alert.details, 1)
			assert.Equal(t, start.Add(5*time.Minute), scheduled.LastAlertTime)

			// The slot is free from 12 minutes, but the next reminder isn't due until 15.
			for range 8 {
				run(scheduled)
			}
			require.Len(t, alert.details, 1)

			run(otherFailingCheck(scheduled))
			require.Len(t, alert.details, 2)
			assert.Equal(t, "other", alert.details[1].Name)
		},
	)
}

func TestRaiseAlerts_SuppressedFirstReportStaysDue(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			alert := &recordingAlert{}
			_, scheduled, run := newLimitedCheck(alert)
			check := &fixedCheck{state: goplum.StateFailing}
			scheduled.Check = check

			// An earlier failure being reported doesn't count towards the next one.
			run(scheduled)
			check.state = goplum.StateGood
			run(scheduled)
			check.state = goplum.StateFailing
			for range 10 {
				run(scheduled)
			}
			require.Len(t, alert.details, 1)

			run(scheduled)
			require.Len(t, alert.details, 2)
			assert.True(t, alert.details[1].IsReminder)
		},
	)
}

func TestRaiseAlerts_FailedSendsDoNotUseGroupAlertLimit(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			alert := &failingAlert{err: errors.New("connection refused")}
			_, scheduled, run := newLimitedCheck(alert)
			start := time.Now()

			run(scheduled)
			require.Len(t, alert.details, 1)
			assert.Equal(t, start, scheduled.LastAlertTime)

			// Failing to send isn't retried until the next reminder, but leaves the slot for others.
			run(scheduled)
			require.Len(t, alert.details, 1)

			alert.err = nil
			run(otherFailingCheck(scheduled))
			require.Len(t, alert.details, 2)
			assert.Equal(t, "other", alert.details[1].Name)

			// The failure still hasn't been reported, so its reminder stays due until the slot is free at 14 minutes.
			for range 11 {
				run(scheduled)
			}
			require.Len(t, alert.details, 2)
			run(scheduled)
			require.Len(t, alert.details, 3)
			assert.Equal(t, "test", alert.details[2].Name)
		},
	)
}

func TestRaiseAlerts_OneSuccessfulSendUsesGroupAlertLimit(t *testing.T) {
	alert := &recordingAlert{}
	plum, scheduled, _ := newLimitedCheck(alert)
	plum.Alerts["broken"] = &failingAlert{err: errors.New("connection refused")}

	plum.RunCheck(scheduled)
	plum.RunCheck(otherFailingCheck(scheduled))
	require.Len(t, alert.details, 1)
	assert.Equal(t, "test", alert.details[0].Name)
}

func loadConfig(t *testing.T, config string) *goplum.Plum {
	t.Helper()
	dir := t.TempDir()
	writeConfig(t, dir, "goplum.conf", config)

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	require.NoError(t, plum.ReadConfig(filepath.Join(dir, "goplum.conf")))
	return plum
}

func TestReadConfig_LinkPrecedence(t *testing.T) {
	const groups = `group "first" {
  defaults {
    link = "https://example.com/first"
  }
}

group "second" {
  defaults {
    link = "https://example.com/second"
  }
}

group "linkless" {
  defaults {
    interval = 1m
  }
}

`

	tests := map[string]struct {
		defaults string
		check    string
		expected string
	}{
		"unset": {},
		"from defaults": {
			defaults: `link = "https://example.com/defaults"`,
			expected: "https://example.com/defaults",
		},
		"group without link keeps defaults": {
			defaults: `link = "https://example.com/defaults"`,
			check:    `groups = ["linkless"]`,
			expected: "https://example.com/defaults",
		},
		"group beats defaults": {
			defaults: `link = "https://example.com/defaults"`,
			check:    `groups = ["first"]`,
			expected: "https://example.com/first",
		},
		"later group beats earlier group": {
			check:    `groups = ["first", "second"]`,
			expected: "https://example.com/second",
		},
		"check beats group and defaults": {
			defaults: `link = "https://example.com/defaults"`,
			check:    "groups = [\"first\"]\n  link = \"https://example.com/check\"",
			expected: "https://example.com/check",
		},
		"check can clear inherited link": {
			defaults: `link = "https://example.com/defaults"`,
			check:    `link = ""`,
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				plum := loadConfig(
					t,
					"defaults {\n  "+tt.defaults+"\n}\n\n"+groups+
						"check debug.random \"c\" {\n  alerts = [\"-\"]\n  "+tt.check+"\n}\n",
				)

				assert.Equal(t, tt.expected, plum.Checks["c"].Config.Link)
			},
		)
	}
}

func TestReadConfig_ValidatesLink(t *testing.T) {
	tests := map[string]struct {
		link string
		ok   bool
	}{
		"absolute":               {link: "https://example.com/runbook", ok: true},
		"placeholders in path":   {link: "https://example.com/{type}/{name}", ok: true},
		"placeholder in host":    {link: "https://{name}.example.com/", ok: true},
		"unknown braces in path": {link: "https://example.com/{other}", ok: true},
		"path only":              {link: "/runbooks/thing"},
		"no scheme":              {link: "wiki.example.com/runbook"},
		"no scheme with port":    {link: "wiki.example.com:8080/runbook"},
		"no host":                {link: "https://"},
		"unknown braces in host": {link: "https://{other}.example.com/"},
		"unparseable":            {link: "https://exa mple.com/"},
		"only a placeholder":     {link: "{name}"},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				writeConfig(
					t,
					dir,
					"goplum.conf",
					"check debug.random \"c\" {\n  alerts = [\"-\"]\n  link = \""+tt.link+"\"\n}\n",
				)

				plum := goplum.NewPlum()
				plum.RegisterPlugins(plugins)
				err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

				if tt.ok {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, "invalid link")
				}
			},
		)
	}
}

func TestReadConfig_ValidatesInheritedLinkWithoutRevealingIt(t *testing.T) {
	const link = `link = "https://user:secret-value@exa mple.com/"`

	tests := map[string]string{
		"defaults": "defaults {\n  " + link + "\n}\n\ncheck debug.random \"c\" {\n  alerts = [\"-\"]\n}\n",
		"group": "group \"g\" {\n  defaults {\n    " + link + "\n  }\n}\n\n" +
			"check debug.random \"c\" {\n  alerts = [\"-\"]\n  groups = [\"g\"]\n}\n",
	}

	for name, config := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				writeConfig(t, dir, "goplum.conf", config)

				plum := goplum.NewPlum()
				plum.RegisterPlugins(plugins)
				err := plum.ReadConfig(filepath.Join(dir, "goplum.conf"))

				require.ErrorContains(t, err, "invalid link")
				assert.NotContains(t, err.Error(), "secret-value")
			},
		)
	}
}

func TestRaiseAlerts_ExpandsLink(t *testing.T) {
	tests := map[string]struct {
		check    string
		link     string
		expected string
	}{
		"name is escaped": {
			check:    "smarts load",
			link:     "https://example.com/{name}",
			expected: "https://example.com/smarts%20load",
		},
		"slashes in name are escaped": {
			check:    "a/b",
			link:     "https://example.com/{name}",
			expected: "https://example.com/a%2Fb",
		},
		"type": {
			check:    "c",
			link:     "https://example.com/{type}",
			expected: "https://example.com/debug.random",
		},
		"every occurrence": {
			check:    "c",
			link:     "https://example.com/{name}/{type}?check={name}",
			expected: "https://example.com/c/debug.random?check=c",
		},
		"other braces are left alone": {
			check:    "c",
			link:     "https://example.com/{other}/{NAME}/{}",
			expected: "https://example.com/{other}/{NAME}/{}",
		},
		"placeholder in name is not expanded": {
			check:    "{type}",
			link:     "https://example.com/{name}",
			expected: "https://example.com/%7Btype%7D",
		},
		"no placeholders": {
			check:    "c",
			link:     "https://example.com/static",
			expected: "https://example.com/static",
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				plum := loadConfig(
					t,
					"alert debug.sysout \"test\" {}\n\ncheck debug.random \""+tt.check+"\" {\n"+
						"  percent_good = 0\n  failing_threshold = 1\n  link = \""+tt.link+"\"\n}\n",
				)
				alert := &recordingAlert{}
				plum.Alerts["test"] = alert

				plum.RunCheck(plum.Checks[tt.check])

				require.Len(t, alert.details, 1)
				assert.Equal(t, tt.expected, alert.details[0].Link)
				assert.NotContains(t, alert.details[0].Text, "example.com")
			},
		)
	}
}

func TestRaiseAlerts_RemindersCarryLink(t *testing.T) {
	plum := loadConfig(
		t,
		"alert debug.sysout \"test\" {}\n\ncheck debug.random \"c\" {\n  percent_good = 0\n"+
			"  failing_threshold = 1\n  reminder = 1h\n  link = \"https://example.com/{name}\"\n}\n",
	)
	alert := &recordingAlert{}
	plum.Alerts["test"] = alert
	check := plum.Checks["c"]

	plum.RunCheck(check)
	check.LastAlertTime = time.Now().Add(-2 * time.Hour)
	plum.RunCheck(check)

	require.Len(t, alert.details, 2)
	assert.True(t, alert.details[1].IsReminder)
	assert.Equal(t, "https://example.com/c", alert.details[1].Link)
}

func TestReadConfig_MessagePrecedence(t *testing.T) {
	plum := loadConfig(
		t,
		"defaults {\n  message = \"defaults\"\n  alerts = [\"-\"]\n}\n\n"+
			"group \"g\" {\n  defaults {\n    message = \"group\"\n  }\n}\n\n"+
			"check debug.random \"plain\" {}\n"+
			"check debug.random \"grouped\" {\n  groups = [\"g\"]\n}\n"+
			"check debug.random \"own\" {\n  groups = [\"g\"]\n  message = \"check\"\n}\n"+
			"check debug.random \"cleared\" {\n  message = \"\"\n}\n",
	)

	assert.Equal(t, "defaults", plum.Checks["plain"].Config.Message)
	assert.Equal(t, "group", plum.Checks["grouped"].Config.Message)
	assert.Equal(t, "check", plum.Checks["own"].Config.Message)
	assert.Empty(t, plum.Checks["cleared"].Config.Message)
}

type resultCheck struct {
	result goplum.Result
}

func (r *resultCheck) Execute(context.Context) goplum.Result {
	return r.result
}

func TestRaiseAlerts_UsesMessage(t *testing.T) {
	const lag, instance = "example.com/p#lag", "example.com/p#label.instance"

	check := &resultCheck{}
	scheduled := &goplum.ScheduledCheck{
		Name:  "replication",
		Check: check,
		Config: &goplum.CheckSettings{
			Alerts:           []string{"*"},
			Timeout:          time.Minute,
			GoodThreshold:    1,
			FailingThreshold: 1,
			Reminder:         time.Hour,
			Message:          "{label.instance} is {lag} behind",
		},
	}
	plum := goplum.NewPlum()
	alert := &recordingAlert{}
	plum.Alerts["test"] = alert
	run := func(result goplum.Result, facts map[goplum.Fact]any) goplum.AlertDetails {
		alert.details = nil
		result.Facts = facts
		check.result = result
		plum.RunCheck(scheduled)
		require.Len(t, alert.details, 1)
		return alert.details[0]
	}

	details := run(goplum.FailingResult("too slow"), map[goplum.Fact]any{lag: 90 * time.Second, instance: "db2"})
	assert.Equal(t, "Check 'replication' is now failing (db2 is 1m30s behind), was indeterminate.", details.Text)
	assert.Equal(t, "db2 is 1m30s behind", details.Message)
	assert.Equal(t, "too slow", details.LastResult.Detail)

	scheduled.LastAlertTime = time.Now().Add(-2 * time.Hour)
	details = run(goplum.FailingResult("too slow"), map[goplum.Fact]any{lag: 2 * time.Minute, instance: "db3"})
	assert.Equal(t, "Check 'replication' is still failing (db3 is 2m0s behind).", details.Text)

	scheduled.LastAlertTime = time.Now().Add(-2 * time.Hour)
	details = run(goplum.FailingResult("timed out"), nil)
	assert.Equal(t, "Check 'replication' is still failing (timed out).", details.Text)
	assert.Empty(t, details.Message)

	details = run(goplum.GoodResult(), map[goplum.Fact]any{lag: time.Second, instance: "db2"})
	assert.Equal(t, "Check 'replication' is now good (db2 is 1s behind), was failing.", details.Text)
}

func TestWebhookAlert_SendsLinkInJson(t *testing.T) {
	tests := map[string]struct {
		setting  string
		expected any
	}{
		"with link":    {setting: `link = "https://example.com/{name}"`, expected: "https://example.com/my%20check"},
		"without link": {},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				bodies := make(chan []byte, 1)
				server := httptest.NewServer(
					nethttp.HandlerFunc(
						func(_ nethttp.ResponseWriter, r *nethttp.Request) {
							body, err := io.ReadAll(r.Body)
							assert.NoError(t, err)
							bodies <- body
						},
					),
				)
				defer server.Close()

				plum := loadConfig(
					t,
					"alert http.webhook \"hook\" {\n  url = \""+server.URL+"\"\n}\n\n"+
						"check debug.random \"my check\" {\n  percent_good = 0\n  failing_threshold = 1\n  "+
						tt.setting+"\n}\n",
				)

				plum.RunCheck(plum.Checks["my check"])

				var payload map[string]any
				require.NoError(t, json.Unmarshal(<-bodies, &payload))
				assert.Equal(t, "my check", payload["name"])
				link, present := payload["link"]
				assert.Equal(t, tt.expected != nil, present)
				assert.Equal(t, tt.expected, link)
			},
		)
	}
}

type startingPlugin struct {
	started bool
}

func (s *startingPlugin) Check(string) goplum.Check { return &fixedCheck{state: goplum.StateGood} }

func (s *startingPlugin) Alert(string) goplum.Alert { return nil }

func (s *startingPlugin) Start(ctx context.Context) (<-chan struct{}, error) {
	s.started = true
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(stopped)
	}()
	return stopped, nil
}

func TestStartPlugins_StopsPluginsWhenContextIsCancelled(t *testing.T) {
	synctest.Test(
		t,
		func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "goplum.conf", "check starter.fixed \"c\" {\n  alerts = [\"-\"]\n}\n")

			starter := &startingPlugin{}
			plum := goplum.NewPlum()
			plum.RegisterPlugins(map[string]goplum.Plugin{"starter": starter})
			require.NoError(t, plum.ReadConfig(filepath.Join(dir, "goplum.conf")))

			ctx, cancel := context.WithCancel(t.Context())
			stopped, err := plum.StartPlugins(ctx)
			require.NoError(t, err)
			assert.True(t, starter.started)

			synctest.Wait()
			select {
			case <-stopped:
				t.Fatal("plugins stopped before the context was cancelled")
			default:
			}

			cancel()
			synctest.Wait()
			select {
			case <-stopped:
			default:
				t.Fatal("plugins didn't stop when the context was cancelled")
			}
		},
	)
}
