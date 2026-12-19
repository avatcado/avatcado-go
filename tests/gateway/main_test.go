package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	avatcado "github.com/avatcado/avatcado-go"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestContract(t *testing.T) {
	fixture, err := loadFixture("../fixtures/contract-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range fixture.Cases {
		t.Run(item.ID, func(t *testing.T) {
			t.Parallel()
			count := 0
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				count++
				if req.URL.Scheme != "http" || req.URL.Host != "127.0.0.1:8080" || item.Request.Method != req.Method || req.URL.RequestURI() != item.Request.Path {
					t.Error("wrong request method or target")
				}
				for name, value := range item.Request.Headers {
					if req.Header.Get(name) != value {
						t.Error("wrong request header " + name)
					}
				}
				if req.Header.Get("Authorization") != "Bearer "+key || req.Header.Get("Accept") != "application/json" || req.Header.Get("User-Agent") != "avatcado-go/"+avatcado.Version {
					t.Error("invalid client headers")
				}
				if req.Body != nil {
					defer req.Body.Close()
					body, err := io.ReadAll(req.Body)
					if err != nil || !equalJSON(item.Request.Body, body) {
						t.Error("wrong request payload")
					}
				} else if item.Request.Body != nil {
					t.Error("missing request payload")
				}
				return &http.Response{StatusCode: item.Response.Status, Header: headers(item.Response.Headers), Body: io.NopCloser(strings.NewReader(string(item.Response.Body)))}, nil
			})
			client, err := avatcado.NewClient(key, avatcado.WithBaseURL("http://127.0.0.1:8080"), avatcado.WithHTTPClient(&http.Client{Transport: transport}))
			if err != nil {
				t.Fatal(err)
			}
			if err := check(context.Background(), client, item); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Error("expected exactly one request")
			}
			for _, callback := range item.Callbacks {
				if err := verify(callback, fixture.WebhookSecret); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestGatewayOrigin(t *testing.T) {
	for _, baseURL := range []string{"", "https://api.avatcado.com", "http://localhost:3000", "http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:8000/", "http://127.0.0.1:8000@example.test", "http://127.0.0.1:8000?bad"} {
		if validOrigin(baseURL) {
			t.Fatal("unsafe gateway accepted")
		}
	}
	if !validOrigin("http://127.0.0.1:65535") {
		t.Fatal("explicit loopback URL rejected")
	}
}
