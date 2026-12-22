package goplum

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxFailuresInMessage = 5

var placeholderRegex = regexp.MustCompile(`\{(\w+)}`)

func describeResult(c *ScheduledCheck, result *Result) string {
	if c.Config == nil || c.Config.Message == "" || result.State != StateFailing {
		return result.Detail
	}

	failures := result.Failures
	if len(failures) == 0 {
		failures = []map[string]any{nil}
	}

	common := map[string]any{"name": c.Name, "type": c.Type, "detail": result.Detail}
	messages := make([]string, 0, len(failures))
	for _, values := range failures {
		messages = append(messages, expandMessage(c.Config.Message, common, values))
	}

	messages = slices.Compact(messages)
	res := strings.Join(messages[:min(len(messages), maxFailuresInMessage)], "; ")
	if extra := len(messages) - maxFailuresInMessage; extra > 0 {
		res += fmt.Sprintf(" and %d more", extra)
	}
	return res
}

// expandMessage leaves placeholders that have no value unchanged.
func expandMessage(message string, common, values map[string]any) string {
	return placeholderRegex.ReplaceAllStringFunc(message, func(placeholder string) string {
		name := strings.Trim(placeholder, "{}")
		value, ok := common[name]
		if !ok {
			value, ok = values[name]
		}
		if !ok {
			return placeholder
		}
		return formatValue(value)
	})
}

func formatValue(value any) string {
	switch v := value.(type) {
	case time.Duration:
		return v.Round(time.Second).String()
	case float64:
		return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}
