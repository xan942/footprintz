// Tests for /api/weather. A local server replays recorded Open-Meteo answers from
// testdata/, so they need no network: run with `go test ./...`.
package main // same package, so the tests can reach unexported functions

import (
	"context"           // handler argument
	"encoding/json"     // reads the answer
	"net/http"          // the fake Open-Meteo handler
	"net/http/httptest" // a local HTTP server for the fake
	"net/url"           // reads the query the code sent
	"os"                // reads the recorded answers
	"strings"           // builds a long place name
	"testing"           // Go's test runner
	"time"              // client timeout

	"github.com/aws/aws-lambda-go/events" // request/response types
)

// fakeMeteo replays testdata/ and remembers the last forecast query.
type fakeMeteo struct {
	status   int        // if not 0, every call answers with this status
	forecast url.Values // the query of the last forecast call
}

func (f *fakeMeteo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.status != 0 { // simulate an Open-Meteo failure
		w.WriteHeader(f.status) // e.g. 429
		return                  // no body
	}
	var file string     // which recorded answer to send
	switch r.URL.Path { // which API was called
	case "/search": // geocoding
		file = "testdata/geocode-none.json"                              // no results
		if strings.EqualFold(r.URL.Query().Get("name"), "Springfield") { // Open-Meteo ignores case
			file = "testdata/geocode-springfield.json" // ten Springfields, Missouri first
		}
	case "/forecast": // forecast
		f.forecast = r.URL.Query()                              // remember what was asked
		file = "testdata/forecast-metric.json"                  // metric by default
		if f.forecast.Get("temperature_unit") == "fahrenheit" { // US units were asked for
			file = "testdata/forecast-us.json" // the US recording
		}
	default: // any other path
		http.NotFound(w, r) // 404
		return              // done
	}
	b, err := os.ReadFile(file) // the recording
	if err != nil {             // testdata/ missing
		http.Error(w, err.Error(), 500) // 500
		return                          // done
	}
	w.Write(b) // the recorded answer
}

// weatherApp returns an app wired to a fake Open-Meteo, and the fake.
func weatherApp(t *testing.T) (*app, *fakeMeteo) {
	f := &fakeMeteo{}                                                                                                           // a fresh fake
	srv := httptest.NewServer(f)                                                                                                // local server on a random port
	t.Cleanup(srv.Close)                                                                                                        // stop it after the test
	om := &openMeteo{client: &http.Client{Timeout: time.Second}, geocode: srv.URL + "/search", forecast: srv.URL + "/forecast"} // the app's client, pointed at the fake
	return &app{weather: om}, f                                                                                                 // the app and the fake
}

// weatherGet sends GET /api/weather with an optional place and headers.
func weatherGet(a *app, place string, headers map[string]string) events.LambdaFunctionURLResponse {
	req := events.LambdaFunctionURLRequest{RawPath: "/api/weather", Headers: map[string]string{}} // the weather route, no headers yet
	req.RequestContext.HTTP.Method = "GET"                                                        // GET
	if place != "" {                                                                              // a place was given
		req.QueryStringParameters = map[string]string{"place": place} // as Lambda delivers ?place=…
	}
	for k, v := range headers { // each extra header
		req.Headers[k] = v // lowercase, as Lambda delivers them
	}
	resp, _ := a.handle(context.Background(), req) // run the router
	return resp                                    // its answer
}

// decode reads a 200 answer or fails the test.
func decode(t *testing.T, resp events.LambdaFunctionURLResponse) weatherAnswer {
	t.Helper()                  // report failures at the caller's line
	if resp.StatusCode != 200 { // not 200
		t.Fatalf("status %d, body %s", resp.StatusCode, resp.Body) // fail
	}
	var ans weatherAnswer                                           // the decoded answer
	if err := json.Unmarshal([]byte(resp.Body), &ans); err != nil { // not the page's JSON
		t.Fatalf("bad JSON: %v", err) // fail
	}
	return ans // the answer
}

// TestWeatherTypedPlace: the first match, US units, feet, full lists.
func TestWeatherTypedPlace(t *testing.T) {
	a, f := weatherApp(t)                                                                            // app and fake
	ans := decode(t, weatherGet(a, "  Springfield ", nil))                                           // spaces around the name are trimmed
	if ans.Place != "Springfield, Missouri, United States" || ans.Approximate || ans.Units != "us" { // first match, typed, US units
		t.Fatalf("got %q approximate=%v units=%s", ans.Place, ans.Approximate, ans.Units) // fail
	}
	if ans.Elevation != 604 { // 184 m in the recording
		t.Fatalf("elevation %v ft, want 604", ans.Elevation) // fail
	}
	if len(ans.Daily) != 7 || len(ans.Hourly) != 24 || ans.Timezone != "America/Chicago" { // 7 days, 24 hours, the place's time zone
		t.Fatalf("daily %d hourly %d tz %s", len(ans.Daily), len(ans.Hourly), ans.Timezone) // fail
	}
	if f.forecast.Get("wind_speed_unit") != "mph" || f.forecast.Get("latitude") != "37.22" { // Springfield, MO rounded to 2 decimals
		t.Fatalf("forecast query %v", f.forecast) // fail
	}
}

// TestWeatherQualifier: "Name, Qualifier" picks the matching state, by name or abbreviation.
func TestWeatherQualifier(t *testing.T) {
	a, _ := weatherApp(t)       // app
	cases := map[string]string{ // typed place → expected label
		"Springfield, MA":       "Springfield, Massachusetts, United States", // abbreviation
		"springfield, illinois": "Springfield, Illinois, United States",      // state name, any case
		"Springfield,Oregon":    "Springfield, Oregon, United States",        // no space after the comma
		"Springfield, us":       "Springfield, Missouri, United States",      // country code: the first US match
	}
	for place, want := range cases { // each case
		if got := decode(t, weatherGet(a, place, nil)).Place; got != want { // the label chosen
			t.Fatalf("%q: got %q, want %q", place, got, want) // fail
		}
	}
}

// TestWeatherNotFound: no results, or a qualifier nothing fits, is 404.
func TestWeatherNotFound(t *testing.T) {
	a, _ := weatherApp(t)                                                 // app
	for _, place := range []string{"Zzqxw", "Springfield, Narnia", "S"} { // no results, nothing fits the qualifier, too short
		if resp := weatherGet(a, place, nil); resp.StatusCode != 404 || resp.Body != `{"error":"place not found"}` { // 404 with the fixed message
			t.Fatalf("%q: status %d body %s", place, resp.StatusCode, resp.Body) // fail
		}
	}
}

// TestWeatherBadPlace: odd characters or too long is 400, and nothing is fetched.
func TestWeatherBadPlace(t *testing.T) {
	a, f := weatherApp(t)                                                                                     // app and fake
	for _, place := range []string{"<script>", "Springfield 62701", "a/b", strings.Repeat("a", maxPlace+1)} { // markup, digits, a slash, too long
		if resp := weatherGet(a, place, nil); resp.StatusCode != 400 { // must be 400
			t.Fatalf("%q: status %d", place, resp.StatusCode) // fail
		}
	}
	if f.forecast != nil { // Open-Meteo was asked for a forecast
		t.Fatal("a forecast was fetched for a bad place") // fail
	}
	if !validPlace("São Paulo") || !validPlace("O'Fallon, MO") || !validPlace("Saint-Étienne") { // accents and punctuation are fine
		t.Fatal("a real place name was rejected") // fail
	}
}

// TestWeatherIPGuess: no place uses CloudFront's headers, metric outside the US.
func TestWeatherIPGuess(t *testing.T) {
	a, f := weatherApp(t)                                 // app and fake
	ans := decode(t, weatherGet(a, "", map[string]string{ // no place, CloudFront's headers
		"cloudfront-viewer-latitude":            "52.52437", // Berlin's coordinates
		"cloudfront-viewer-longitude":           "13.41053",
		"cloudfront-viewer-city":                "Berlin",      // city
		"cloudfront-viewer-country-region-name": "Land Berlin", // region
		"cloudfront-viewer-country-name":        "Germany",     // country name
		"cloudfront-viewer-country":             "DE",          // country code: not a US-unit country
	}))
	if ans.Place != "Berlin, Land Berlin, Germany" || !ans.Approximate || ans.Units != "metric" { // IP guess, metric
		t.Fatalf("got %q approximate=%v units=%s", ans.Place, ans.Approximate, ans.Units) // fail
	}
	if f.forecast.Get("temperature_unit") != "" || f.forecast.Get("latitude") != "52.52" || f.forecast.Get("longitude") != "13.41" { // no unit switches, coordinates rounded
		t.Fatalf("forecast query %v", f.forecast) // fail
	}
}

// TestWeatherNoLocation: no place and no usable coordinates is 404 "location unknown".
func TestWeatherNoLocation(t *testing.T) {
	a, _ := weatherApp(t)                  // app
	for _, h := range []map[string]string{ // header sets with no usable coordinates
		nil, // no headers
		{"cloudfront-viewer-latitude": "NaN", "cloudfront-viewer-longitude": "0"}, // not a number
		{"cloudfront-viewer-latitude": "91", "cloudfront-viewer-longitude": "0"},  // off the globe
	} {
		if resp := weatherGet(a, "", h); resp.StatusCode != 404 || resp.Body != `{"error":"location unknown"}` { // 404 with the fixed message
			t.Fatalf("%v: status %d body %s", h, resp.StatusCode, resp.Body) // fail
		}
	}
}

// TestWeatherUpstreamDown: an Open-Meteo error is 502 with a fixed message.
func TestWeatherUpstreamDown(t *testing.T) {
	a, f := weatherApp(t)                                                                                                            // app and fake
	f.status = 429                                                                                                                   // over Open-Meteo's daily limit
	if resp := weatherGet(a, "Springfield", nil); resp.StatusCode != 502 || resp.Body != `{"error":"weather service unavailable"}` { // a typed place, so geocoding fails first
		t.Fatalf("status %d body %s", resp.StatusCode, resp.Body) // fail
	}
}

// TestWeatherMethod: only GET is allowed.
func TestWeatherMethod(t *testing.T) {
	a, _ := weatherApp(t)                                                                                // app
	resp, _ := a.handle(context.Background(), request("POST", "/api/weather", "application/json", "{}")) // POST to the weather route
	if resp.StatusCode != 405 || resp.Headers["allow"] != "GET" {                                        // 405, and GET is the only method listed
		t.Fatalf("status %d allow %q", resp.StatusCode, resp.Headers["allow"]) // fail
	}
}
