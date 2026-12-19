// Command gateway checks the installed client through an explicit synthetic loopback gateway.
// It never reads application credentials and has no production fallback.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
)

var loopback = regexp.MustCompile(`^http://127[.]0[.]0[.]1:[1-9][0-9]{0,4}$`)

func validOrigin(raw string) bool {
	if !loopback.MatchString(raw) {
		return false
	}
	port, err := strconv.Atoi(strings.TrimPrefix(raw, "http://127.0.0.1:"))
	return err == nil && port <= 65535
}

func run(baseURL, file string) error {
	if !validOrigin(baseURL) {
		return errors.New("explicit loopback gateway required")
	}
	f, err := loadFixture(file)
	if err != nil {
		return err
	}
	const budget = 5 * time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	httpClient := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer httpClient.CloseIdleConnections()
	client, err := avatcado.NewClient(key, avatcado.WithBaseURL(baseURL), avatcado.WithTimeout(budget), avatcado.WithTotalTimeout(budget), avatcado.WithRetries(0), avatcado.WithHTTPClient(httpClient))
	if err != nil {
		return err
	}
	// The gateway waits for the full request set before releasing responses.
	done := make(chan error, len(f.Cases))
	for _, item := range f.Cases {
		go func() { done <- check(ctx, client, item) }()
	}
	for range f.Cases {
		if err := <-done; err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/__sdk/callbacks", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var callbacks []callback
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil || response.StatusCode != 200 || json.Unmarshal(raw, &callbacks) != nil || !reflect.DeepEqual(f.callbacks, callbacks) {
		return errors.New("callbacks differ")
	}
	for _, item := range callbacks {
		if err := verify(item, f.WebhookSecret); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	file := "contract.json"
	if len(os.Args) == 2 {
		file = os.Args[1]
	}
	if len(os.Args) > 2 || run(os.Getenv("AVATCADO_BASE_URL"), file) != nil {
		fmt.Fprintln(os.Stderr, "Go gateway checks failed")
		os.Exit(1)
	}
	fmt.Println("Go gateway checks passed")
}
