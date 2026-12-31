// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"reflect"
	"testing"
)

func TestMeasurementPricesEachRoute(t *testing.T) {
	t.Parallel()
	// The request has one shared byte and two embedding inputs. With the
	// narrower width, the five text bytes need more tokens than the two IDs.
	// With the wider width, both items need two tokens by themselves. Keep the
	// first item in that tie, even though adding the shared byte rounds differently.
	body := []byte(`{
		"input":["s",{"type":"input_image","image_url":"example"},
			{"type":"input_audio","input_audio":{"format":"wav","data":"UklGRiwAAABXQVZFZm10IBAAAAABAAEAQB8AAEAfAAABAAgAZGF0YQgAAABhYmNkZWZnaA=="}}],
		"tools":[{"name":"x"}],
		"requests":[{"content":[1,2]},{"content":"abcde"}],
		"cache_control":{"type":"ephemeral","ttl":"1h"}
	}`)
	measured := Measure(body)
	for _, test := range []struct {
		name  string
		price Price
		want  Quote
	}{
		{
			name: "narrow with a price tier",
			price: Price{
				BytesPerToken: 1, ExpectedOutput: 3,
				InputUSD: "1e-6", OutputUSD: "2e-6", ImageUSD: "0.001", AudioSecondUSD: "0.0015",
				Tiers: []PriceTier{{AboveInput: 12, InputUSD: "3e-6", OutputUSD: "4e-6"}},
			},
			want: Quote{
				Usage:        Usage{Input: 22, Output: 3, CacheWrite: 22, CacheWrite1h: 22, Images: 1, AudioMS: 1},
				ContextInput: 20, Expected: 1146, Maximum: 1170, Known: true,
			},
		},
		{
			name: "wide with different rates and output",
			price: Price{
				BytesPerToken: 4, ExpectedOutput: 5,
				InputUSD: "2e-6", OutputUSD: "3e-6", ImageUSD: "0.0004", AudioSecondUSD: "0.001",
			},
			want: Quote{
				Usage:        Usage{Input: 8, Output: 5, CacheWrite: 8, CacheWrite1h: 8, Images: 1, AudioMS: 1},
				ContextInput: 7, Expected: 448, Maximum: 460, Known: true,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := measured.Quote(9, test.price)
			if !reflect.DeepEqual(got, Estimate(body, 9, test.price)) {
				t.Fatalf("reused and direct quotes disagree: %+v", got)
			}
			got.Components = nil
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestMeasurementUnavailable(t *testing.T) {
	t.Parallel()
	validPrice := Price{InputUSD: "1e-6"}
	for _, test := range []struct {
		name, body string
		price      Price
		output     int64
		component  string
	}{
		{"malformed JSON", `{"input":1`, validPrice, 0, "request"},
		{"trailing JSON", `{} {}`, validPrice, 0, "request"},
		{"non-object JSON", `[]`, validPrice, 0, ""},
		{"null JSON", `null`, validPrice, 0, ""},
		{"invalid rate before shape", `null`, Price{InputUSD: "-1"}, 0, "request"},
		{"negative output before shape", `[]`, validPrice, -1, "request"},
		{"opaque input", `{"previous_response_id":"id"}`, validPrice, 0, "attachment"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := []byte(test.body)
			got := Measure(body).Quote(test.output, test.price)
			if !reflect.DeepEqual(got, Estimate(body, test.output, test.price)) ||
				got.Known || !got.Incomplete || got.Input != 0 || got.Expected != 0 {
				t.Fatalf("unexpected quote: %+v", got)
			}
			if test.component == "" {
				if len(got.Components) != 0 {
					t.Fatal(got.Components)
				}
			} else if len(got.Components) == 0 || got.Components[0].Name != test.component || got.Components[0].Accuracy != Unavailable {
				t.Fatal(got.Components)
			}
		})
	}
}
