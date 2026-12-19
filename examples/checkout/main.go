// Command checkout demonstrates one store's VAT review policy using synthetic lookups.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
	"github.com/avatcado/avatcado-go/avatcadotest"
)

func check(ctx context.Context, client *avatcado.Client, number string) string {
	answer, err := client.VAT.Validate(ctx, number, nil)
	var problem *avatcado.APIError
	switch {
	case errors.As(err, &problem) && problem.Code == "invalid_vat_format" && errors.Is(err, avatcado.ErrInvalidRequest):
		return "Correct format"
	case errors.Is(err, avatcado.ErrUnavailable), errors.Is(err, avatcado.ErrNetwork), errors.Is(err, avatcado.ErrRateLimited),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "Retry later"
	case err != nil:
		return "Review"
	case answer.Meta.Stale || answer.Meta.Cached || answer.Meta.SourceStatus != avatcado.SourceLive:
		return "Review"
	case answer.Data.Valid:
		return "Verified"
	default:
		return "Unregistered"
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	scenarios := map[string]struct {
		number  string
		outcome avatcadotest.Outcome
	}{
		"valid":     {"DE111111111", avatcadotest.Valid},
		"invalid":   {"DE000000000", avatcadotest.Invalid},
		"malformed": {"DE123", avatcadotest.Malformed},
		"outage":    {"DE999999999", avatcadotest.Unavailable},
		"stale":     {"DE555555555", avatcadotest.Stale},
	}
	if len(args) == 0 {
		args = []string{"valid", "invalid", "malformed", "outage", "stale"}
	}
	for _, name := range args {
		scenario, ok := scenarios[name]
		if !ok {
			return errors.New("choose valid, invalid, malformed, outage or stale")
		}
		mock := avatcadotest.New().VAT(scenario.number, scenario.outcome)
		client, err := mock.Client()
		if err != nil {
			return err
		}
		decision := check(ctx, client, scenario.number)
		if err := mock.Verify(); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "%-12s %s\n", name, decision); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := run(ctx, os.Args[1:], os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
