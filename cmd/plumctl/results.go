package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"chameth.com/goplum/api"
	"github.com/spf13/cobra"
)

var resultsCommand = &cobra.Command{
	Use:     "results",
	Short:   "Streams check results from the server",
	Args:    cobra.NoArgs,
	PreRunE: ConnectToApi,
	Run: func(cmd *cobra.Command, args []string) {
		resultClient, err := client.Results(context.Background(), &api.Empty{})
		if err != nil {
			bailf("unable to stream results: %v", err)
		}

		if err := printResults(resultClient, os.Stdout); err != nil {
			bailf("unable to stream results: %v", err)
		}
	},
}

func init() {
	rootCommand.AddCommand(resultsCommand)
}

func printResults(stream api.GoPlum_ResultsClient, out io.Writer) error {
	for {
		res, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, formatResult(res)); err != nil {
			return err
		}
	}
}

func formatResult(res *api.Result) string {
	parts := []string{
		time.Unix(res.GetTime(), 0).Format(time.RFC3339),
		escape(res.GetCheck()),
		res.GetResult().String(),
	}
	if res.GetDetail() != "" {
		parts = append(parts, strconv.Quote(res.GetDetail()))
	}

	facts := slices.SortedFunc(
		slices.Values(res.GetFacts()),
		func(a, b *api.Fact) int { return cmp.Compare(a.GetName(), b.GetName()) },
	)
	for _, fact := range facts {
		_, name, ok := strings.Cut(fact.GetName(), "#")
		if !ok {
			name = fact.GetName()
		}
		parts = append(parts, escape(name)+"="+formatFact(fact))
	}
	return strings.Join(parts, " ")
}

// durationFacts are sent as plain integers, so can only be told apart by name.
var durationFacts = []string{
	"chameth.com/goplum#check_time",
	"chameth.com/goplum#response_time",
	"chameth.com/goplum/plugins/heartbeat#age",
	"chameth.com/goplum/plugins/heartbeat#monitoring_time",
	"chameth.com/goplum/plugins/http#certificate_validity",
}

func formatFact(fact *api.Fact) string {
	switch v := fact.GetValue().(type) {
	case *api.Fact_Int:
		if slices.Contains(durationFacts, fact.GetName()) {
			return time.Duration(v.Int).Round(time.Microsecond).String()
		}
		return strconv.FormatInt(v.Int, 10)
	case *api.Fact_Float:
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
	case *api.Fact_Str:
		return strconv.Quote(v.Str)
	default:
		return "?"
	}
}

// escape quotes text if it has anything in it that could be confusing on a line with other fields, or that a terminal
// might act on.
func escape(text string) string {
	quoted := strconv.Quote(text)
	if text == "" || strings.Contains(text, " ") || quoted != `"`+text+`"` {
		return quoted
	}
	return text
}
