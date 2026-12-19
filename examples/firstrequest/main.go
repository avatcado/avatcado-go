package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

func run(key string, transport *http.Client, out io.Writer) error {
	if !strings.HasPrefix(key, "avat_test_") || key == "avat_test_" {
		return errors.New("set AVATCADO_TEST_KEY to a test key")
	}
	client, err := avatcado.NewClient(key, avatcado.WithHTTPClient(transport))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := client.VAT.Validate(ctx, "DE111111111", nil)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, result.Data.Valid, result.Meta.Mode)
	return err
}

func main() {
	if err := run(os.Getenv("AVATCADO_TEST_KEY"), http.DefaultClient, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
