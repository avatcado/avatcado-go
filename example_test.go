package avatcado_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	avatcado "github.com/avatcado/avatcado-go"
	"github.com/avatcado/avatcado-go/avatcadotest"
)

func ExampleVATService_Validate() {
	mock := avatcadotest.New().VAT("DE000000000", avatcadotest.Invalid).VAT("DE999999999", avatcadotest.Unavailable)
	client, err := mock.Client()
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, number := range []string{"DE000000000", "DE999999999"} {
		response, err := client.VAT.Validate(ctx, number, nil)
		switch {
		case errors.Is(err, avatcado.ErrUnavailable):
			fmt.Println("Try again later")
		case err != nil:
			fmt.Println("Review the request")
		case response.Meta.Stale:
			fmt.Println("Review the cached answer")
		case response.Data.Valid:
			fmt.Println("Registered")
		default:
			fmt.Println("Unregistered")
		}
	}
	if err := mock.Verify(); err != nil {
		panic(err)
	}
	// Output:
	// Unregistered
	// Try again later
}

func ExampleVATService_ValidateBatch() {
	mock := avatcadotest.New().Respond(avatcadotest.Exchange{
		Method: "POST", Path: "/v1/validate/batch",
		RequestBody: `{"vat_numbers":["DE000000000","DE999999999"],"cache":false}`,
		Status:      200,
		Body: `{"data":{"results":[
   {"data":{"valid":false,"vat_number":"DE000000000","country_code":"DE","company":null,"requested_at":"2026-01-15T12:00:00Z"},
    "meta":{"source":"test","source_status":"live","cached":false,"stale":false}},
   {"error":{"code":"upstream_unavailable","message":"Unavailable","vat_number":"DE999999999"},"meta":{"vat_number":"DE999999999"}}
  ],"summary":{"total":2,"succeeded":1,"failed":1}},"meta":{"request_id":"offline"}}`,
	})
	client, err := mock.Client()
	if err != nil {
		panic(err)
	}
	batch, err := client.VAT.ValidateBatch(context.Background(), []string{"DE000000000", "DE999999999"}, &avatcado.VATOptions{Cache: avatcado.Bool(false)})
	if err != nil {
		panic(err)
	}
	for i, item := range batch.Data.Results {
		if item.Error != nil {
			fmt.Println(i, "needs review")
			continue
		}
		fmt.Println(i, "valid", item.Data.Valid)
	}
	if err := mock.Verify(); err != nil {
		panic(err)
	}
	// Output:
	// 0 valid false
	// 1 needs review
}

func ExampleVerifyWebhook() {
	raw := []byte(`{"event":"test","data":{"message":"Receiver connected"},"created_at":"2026-01-15T12:00:00Z"}`)
	now := time.Unix(1768478400, 0)
	h := avatcadotest.SignWebhook(raw, "synthetic", now)
	event, err := avatcado.VerifyWebhook(raw, h, "synthetic", &avatcado.WebhookOptions{Now: now})
	if err != nil {
		panic(err)
	}
	switch event.(type) {
	case *avatcado.TestEvent:
		fmt.Println("Connection verified")
	case *avatcado.ValidationCompletedEvent, *avatcado.ValidationFailedEvent, *avatcado.BatchCompletedEvent:
		fmt.Println("Record this signed job once")
	}
	// Output:
	// Connection verified
}
