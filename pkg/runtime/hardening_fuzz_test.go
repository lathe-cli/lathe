package runtime

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func FuzzJSONPrecision(f *testing.F) {
	for _, value := range []string{"9007199254740993", "18446744073709551615", "1.234567890123456789", "9.876543210987654321e30", `[[18446744073709551615],{"x":9007199254740993}]`} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if len(value) > 4096 || !json.Valid([]byte(value)) {
			t.Skip()
		}
		expected, err := decodeNumberPreserving([]byte(value))
		if err != nil {
			t.Fatal(err)
		}
		canonical, _ := json.Marshal(expected)
		if _, ok := expected.(json.Number); ok {
			setBody, err := buildBodyFromSet([]string{"keep=" + value}, nil)
			if err != nil {
				t.Fatal(err)
			}
			setRoot, err := decodeNumberPreserving(setBody)
			if err != nil {
				t.Fatal(err)
			}
			number, _ := getNestedPath(setRoot, "keep")
			raw, _ := json.Marshal(number)
			if !bytes.Equal(raw, canonical) {
				t.Fatalf("--set lost precision: %s != %s", raw, canonical)
			}
		}
		for _, suffix := range []string{"}", "]", " true"} {
			if _, err := decodeNumberPreserving([]byte(value + suffix)); err == nil {
				t.Fatalf("accepted trailing tokens %q", value+suffix)
			}
		}
		body, err := buildEnvelopeBody(CommandSpec{}, `{"variables":{}}`, "variables", nil, nil, nil, nil, []byte(`{"keep":`+value+`}`), true)
		if err != nil {
			t.Fatal(err)
		}
		rootBody, _ := decodeNumberPreserving(body)
		for _, input := range []any{body, json.RawMessage(body), rootBody} {
			updated, err := setBodyParam(input, "variables.after", "next")
			if err != nil {
				t.Fatal(err)
			}
			root, err := decodeNumberPreserving(updated)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := getNestedPath(root, "variables.keep")
			raw, _ := json.Marshal(got)
			if !bytes.Equal(raw, canonical) {
				t.Fatalf("precision lost: got %s want %s", raw, canonical)
			}
		}
	})
}

func FuzzTransportBounds(f *testing.F) {
	for _, seed := range []struct {
		mode uint8
		data string
	}{{0, "{]"}, {0, `{"items":{},"next":"x"}`}, {0, `{"items":[],"next":42}`}, {0, `{"items":[1],"next":"same"}`}, {1, "data: {]\n\n"}, {2, "{]\n"}, {2, strings.Repeat("x", (1<<20)+1)}, {1, strings.Repeat("data: "+strings.Repeat("x", 1000)+"\n", 4200) + "\n"}, {3, "42"}, {3, ""}, {3, "https://foreign.invalid/jobs/42"}} {
		f.Add(seed.mode, seed.data)
	}
	f.Fuzz(func(t *testing.T, mode uint8, data string) {
		if len(data) > 8<<20 {
			t.Skip()
		}
		if (mode%4 == 0 || mode%4 == 3) && len(data) > 8192 {
			t.Skip()
		}
		switch mode % 4 {
		case 0:
			calls := 0
			opts := ClientOptions{MaxRetries: -1, Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(data))}, nil
			})}
			_, err := PaginateAll(t.Context(), "api.example", "GET", "/items", nil, opts, PaginationHint{Strategy: "cursor", TokenParam: "after", TokenField: "next"}, "items", 3)
			_, validErr := extractItemsStrict([]byte(data), "items")
			token, tokenErr := paginationToken([]byte(data), "next")
			if (validErr != nil || tokenErr != nil || token != "") && (err == nil || ClassifyError(err).Code != CodeAPIError) {
				t.Fatalf("invalid response succeeded: %q", data)
			}
			if calls > 3 {
				t.Fatalf("pagination exceeded request bound: %d", calls)
			}
		case 1, 2:
			invalid := false
			handle := func(_ string, payload []byte) error {
				_, err := decodeNumberPreserving(payload)
				invalid = err != nil
				return err
			}
			var err error
			if mode%4 == 1 {
				err = readSSE(strings.NewReader(data), handle)
			} else {
				err = readNDJSON(strings.NewReader(data), handle)
			}
			if invalid && err == nil {
				t.Fatal("invalid stream event was accepted")
			}
			if mode%4 == 2 && len(data) > maxSSELineBytes && !strings.Contains(data, "\n") && err == nil {
				t.Fatal("oversized NDJSON frame was accepted")
			}
		case 3:
			calls := 0
			opts := ClientOptions{MaxRetries: -1, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "api.example" {
					t.Error("polling crossed the host boundary")
				}
				status := 200
				header := http.Header{}
				if calls == 1 {
					status = 202
					if !strings.ContainsAny(data, "\r\n") {
						header.Set("Location", data)
					}
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}
			_, err := InvokeOperation(t.Context(), CommandSpec{Method: "POST", PathTpl: "/jobs/start"}, OperationInput{}, OperationOptions{Hostname: "api.example", Client: opts, Wait: true})
			if data == "" && err == nil {
				t.Fatal("202 without Location reported completion")
			}
			if calls > 2 {
				t.Fatalf("poll request count = %d", calls)
			}
		}
	})
}
