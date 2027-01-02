package internal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
)

func DecodeSettings(src *map[string]any, targets ...any) error {
	unused := make([][]string, len(targets))

	for i := range targets {
		dst := targets[i]

		metadata := mapstructure.Metadata{}
		dec, err := mapstructure.NewDecoder(
			&mapstructure.DecoderConfig{
				WeaklyTypedInput: true,
				TagName:          "config",
				Metadata:         &metadata,
				Result:           dst,
				DecodeHook:       mapstructure.ComposeDecodeHookFunc(requireDurationUnits, rejectMisleadingTypes),
			},
		)
		if err != nil {
			return err
		}

		if err := dec.Decode(*src); err != nil {
			return err
		}

		unused[i] = metadata.Unused
	}

	for _, key := range slices.Sorted(slices.Values(slices.Concat(unused...))) {
		if !slices.ContainsFunc(unused, func(keys []string) bool { return !coversKey(keys, key) }) {
			return fmt.Errorf("unknown configuration key: %s", key)
		}
	}

	return nil
}

// coversKey checks whether keys has the given key or one that it's nested in. Targets that don't know about a block
// only list the block itself as unused, and not the keys in it.
func coversKey(keys []string, key string) bool {
	return slices.ContainsFunc(
		keys,
		func(k string) bool {
			return strings.EqualFold(k, key) || strings.HasPrefix(strings.ToLower(key), strings.ToLower(k)+".")
		},
	)
}

// FlattenSettings is the reverse of DecodeSettings: it returns the settings in a struct by the names used for them in
// config files. Nested settings have dotted names, and unset pointers are left out.
func FlattenSettings(src any) map[string]any {
	res := make(map[string]any)
	flattenSettings(res, "", reflect.ValueOf(src))
	return res
}

func flattenSettings(dst map[string]any, prefix string, v reflect.Value) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}

	for field, value := range v.Fields() {
		if !field.IsExported() {
			continue
		}

		name, options, _ := strings.Cut(field.Tag.Get("config"), ",")
		if name == "" {
			name = strings.ToLower(field.Name)
		}

		for value.Kind() == reflect.Pointer && !value.IsNil() {
			value = value.Elem()
		}
		switch {
		case value.Kind() == reflect.Pointer:
		case value.Kind() == reflect.Struct && options == "squash":
			flattenSettings(dst, prefix, value)
		case value.Kind() == reflect.Struct:
			flattenSettings(dst, prefix+name+".", value)
		default:
			dst[prefix+name] = value.Interface()
		}
	}
}

// requireDurationUnits stops plain numbers being decoded into durations, where they'd be read as nanoseconds. Zero
// is allowed, as it means the same in any unit.
func requireDurationUnits(from, to reflect.Type, data any) (any, error) {
	if to == reflect.TypeFor[time.Duration]() && from != to {
		if v := reflect.ValueOf(data); (v.CanInt() && v.Int() == 0) || (v.CanFloat() && v.Float() == 0) {
			return time.Duration(0), nil
		}
		return nil, fmt.Errorf("expected a duration with units, such as 30s, got %v", data)
	}
	return data, nil
}

// rejectMisleadingTypes stops durations being used as a number of nanoseconds, and booleans as the text "1" or "0".
func rejectMisleadingTypes(from, to reflect.Type, data any) (any, error) {
	isText := to.Kind() == reflect.String
	isNumber := to.Kind() >= reflect.Int && to.Kind() <= reflect.Float64

	switch {
	case from == reflect.TypeFor[time.Duration]() && isText:
		return nil, fmt.Errorf("expected a quoted string, got the duration %v", data)
	case from == reflect.TypeFor[time.Duration]() && from != to && isNumber:
		return nil, fmt.Errorf("expected a number, got the duration %v", data)
	case from.Kind() == reflect.Bool && isText:
		return nil, fmt.Errorf("expected a quoted string, got the boolean %v", data)
	default:
		return data, nil
	}
}

// ValidateHTTPURL checks a URL setting is an absolute http or https URL. Errors don't include the URL, as it may
// contain credentials.
func ValidateHTTPURL(raw string) error {
	if len(raw) == 0 {
		return errors.New("missing required argument: url")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", WithoutURL(err))
	}

	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("invalid url: must be an absolute http or https URL")
	}

	return nil
}

var validNetworks = []string{"tcp", "tcp4", "tcp6"}

// ValidateNetwork checks a network setting is one that checks can dial: tcp, or tcp4/tcp6 to force an IP version.
func ValidateNetwork(network string) error {
	if !slices.Contains(validNetworks, network) {
		return fmt.Errorf("invalid network %q: must be one of %s", network, strings.Join(validNetworks, ", "))
	}
	return nil
}

// WithoutURL strips the URL from a url.Error, as it may contain credentials.
func WithoutURL(err error) error {
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		return urlErr.Err
	}
	return err
}

// FollowPOSTRedirects is a CheckRedirect policy that stops at redirects which would turn a POST into an empty GET.
// The client then returns the redirect itself, so callers must treat a 3xx status as an error.
func FollowPOSTRedirects(req *http.Request, via []*http.Request) error {
	if req.Method != http.MethodPost || len(via) >= 10 {
		return http.ErrUseLastResponse
	}
	return nil
}

var jsonClient = http.Client{Timeout: 20 * time.Second, CheckRedirect: FollowPOSTRedirects}

// PostJSON sends payload to the webhook at url. Errors name the service but don't include the URL, as it may contain
// credentials.
func PostJSON(service, url string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return WithoutURL(err)
	}

	req.Header.Add("Content-Type", "application/json")
	res, err := jsonClient.Do(req)
	if err != nil {
		return WithoutURL(err)
	}

	defer res.Body.Close()

	if res.StatusCode >= 300 {
		return fmt.Errorf("bad response from %s: HTTP %d", service, res.StatusCode)
	}

	return nil
}

const headerNameChars = "!#$%&'*+-.^_`|~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// AddHeaders parses "Name: Value" entries into dst. It rejects anything net/http would refuse to send, so entries
// that pass here can't fail later for being malformed. Errors give the entry's position instead of its content.
func AddHeaders(dst http.Header, headers []string) error {
	for i, h := range headers {
		name, value, ok := strings.Cut(h, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)

		invalidValue := strings.ContainsFunc(
			value,
			func(r rune) bool {
				return (r < ' ' && r != '\t') || r == 0x7f
			},
		)
		if !ok || len(name) == 0 || strings.Trim(name, headerNameChars) != "" || invalidValue {
			return fmt.Errorf("invalid header at position %d, expected format \"Name: Value\"", i+1)
		}

		dst.Add(name, value)
	}

	return nil
}
