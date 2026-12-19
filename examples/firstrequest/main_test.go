package main

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/avatcado/avatcado-go/avatcadotest"
)

func TestFirstRequest(t *testing.T) {
	for _, key := range []string{"", "avat_live_disallowed", "avat_test_"} {
		mock := avatcadotest.New()
		if run(key, &http.Client{Transport: mock}, &bytes.Buffer{}) == nil || mock.Calls() != 0 {
			t.Error("wrong credential accepted")
		}
	}
	mock := avatcadotest.New().VAT("DE111111111", avatcadotest.Valid)
	var output bytes.Buffer
	if err := run("avat_test_sdk_fixture", &http.Client{Transport: mock}, &output); err != nil || output.String() != "true test\n" || mock.Verify() != nil {
		t.Fatal("unexpected first request result")
	}
}
