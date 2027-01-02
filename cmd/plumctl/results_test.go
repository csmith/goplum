package main

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"chameth.com/goplum/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeResultStream struct {
	api.GoPlum_ResultsClient
	results []*api.Result
	err     error
}

func (f *fakeResultStream) Recv() (*api.Result, error) {
	if len(f.results) == 0 {
		return nil, f.err
	}
	res := f.results[0]
	f.results = f.results[1:]
	return res, nil
}

func TestPrintResults_endOfStreamIsNotAnError(t *testing.T) {
	result := &api.Result{Check: "web"}
	stream := &fakeResultStream{
		results: []*api.Result{result},
		err:     io.EOF,
	}

	out := &bytes.Buffer{}
	require.NoError(t, printResults(stream, out))
	assert.Equal(t, formatResult(result)+"\n", out.String())
}

func TestPrintResults_returnsStreamErrors(t *testing.T) {
	failure := errors.New("connection reset")
	stream := &fakeResultStream{err: failure}

	require.ErrorIs(t, printResults(stream, &bytes.Buffer{}), failure)
}

func TestFormatResult(t *testing.T) {
	at := time.Date(2026, 12, 24, 20, 54, 12, 0, time.Local)
	tests := map[string]struct {
		result *api.Result
		want   string
	}{
		"no detail or facts": {
			&api.Result{Check: "web", Result: api.Status_GOOD},
			"web GOOD",
		},
		"detail and facts": {
			&api.Result{
				Check:  "web",
				Result: api.Status_FAILING,
				Detail: "Bad status code: 503",
				Facts: []*api.Fact{
					{
						Name:  "chameth.com/goplum/plugins/http#status_code",
						Value: &api.Fact_Int{Int: 503},
					},
					{
						Name:  "chameth.com/goplum#check_time",
						Value: &api.Fact_Int{Int: 21_226_400},
					},
					{
						Name:  "load",
						Value: &api.Fact_Float{Float: 0.5},
					},
				},
			},
			`web FAILING "Bad status code: 503" check_time=21.226ms status_code=503 load=0.5`,
		},
		"untrusted text": {
			&api.Result{
				Check:  "my \x1b[31mcheck",
				Detail: "one\ntwo\x1b]0;title\a \u202e\u009b",
				Facts: []*api.Fact{
					{
						Name:  "a#b\nc",
						Value: &api.Fact_Str{Str: "x\r\x7fé"},
					},
				},
			},
			`"my \x1b[31mcheck" INDETERMINATE "one\ntwo\x1b]0;title\a \u202e\u009b" "b\nc"="x\r\x7fé"`,
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				tt.result.Time = at.Unix()
				assert.Equal(t, at.Format(time.RFC3339)+" "+tt.want, formatResult(tt.result))
			},
		)
	}
}
