// Weather for the /weather/ page: a typed place name, or the viewer's CloudFront
// location guess, goes in; Open-Meteo's forecast comes out, trimmed to the fields the
// page shows. The place and coordinates are never logged.
package main // same program as main.go

import (
	"context"       // the request's deadline, passed to each Open-Meteo call
	"encoding/json" // reads Open-Meteo's JSON and writes the answer
	"errors"        // unwraps the HTTP client's error
	"fmt"           // builds error messages
	"io"            // caps how much of an answer is read
	"log"           // writes to CloudWatch Logs
	"math"          // rounds coordinates and converts elevation
	"net/http"      // the HTTP client for Open-Meteo
	"net/url"       // builds query strings safely
	"strconv"       // numbers to text and back
	"strings"       // trimming, splitting and comparing place names
	"time"          // per-call timeout
	"unicode"       // letter checks for place names
	"unicode/utf8"  // checks text is valid UTF-8

	"github.com/aws/aws-lambda-go/events" // the function URL request/response types
)

const (
	weatherPath  = "/api/weather"  // the weather route
	maxPlace     = 80              // longest place name accepted, in bytes (the page's field allows 80 characters)
	upstreamWait = 2 * time.Second // longest wait for one Open-Meteo call
	maxUpstream  = 1 << 20         // largest Open-Meteo answer read: 1 MB (a real one is about 4 KB)
	metresToFeet = 3.28084         // feet in one metre
)

// openMeteo calls Open-Meteo's geocoding and forecast APIs; tests point the URLs at a local server.
type openMeteo struct {
	client   *http.Client // shared HTTP client, reused across requests for its open connections
	geocode  string       // geocoding search URL
	forecast string       // forecast URL
}

// newOpenMeteo returns a client for the real Open-Meteo APIs.
func newOpenMeteo() *openMeteo {
	return &openMeteo{ // the real endpoints
		client:   &http.Client{Timeout: upstreamWait},              // gives up on a call after 2 s
		geocode:  "https://geocoding-api.open-meteo.com/v1/search", // place name → coordinates
		forecast: "https://api.open-meteo.com/v1/forecast",         // coordinates → weather
	}
}

// spot is a place to forecast and what to call it on the page.
type spot struct {
	lat, lon    float64 // coordinates in degrees
	label       string  // e.g. "Springfield, Illinois, United States"
	country     string  // two-letter country code; picks the units
	approximate bool    // true when it came from the viewer's IP, not a typed name
}

// weatherAnswer is the JSON the page reads (the weather repo's js/mock.js is a sample).
type weatherAnswer struct {
	Place       string        `json:"place"`              // place name
	Approximate bool          `json:"approximate"`        // guessed from the IP
	Units       string        `json:"units"`              // "us" or "metric"
	Timezone    string        `json:"timezone"`           // IANA name, e.g. America/Chicago
	UTCOffset   int           `json:"utc_offset_seconds"` // offset from GMT in seconds
	Elevation   float64       `json:"elevation"`          // feet for "us", metres for "metric"
	Current     currentAnswer `json:"current"`            // conditions now
	Daily       []dayAnswer   `json:"daily"`              // 7 days, today first
	Hourly      []hourAnswer  `json:"hourly"`             // 24 hours from the current hour
}

// currentAnswer is the current conditions.
type currentAnswer struct {
	Temperature   float64 `json:"temperature"`    // air temperature
	Apparent      float64 `json:"apparent"`       // feels-like temperature
	Code          int     `json:"code"`           // WMO weather code
	IsDay         int     `json:"is_day"`         // 1 by day, 0 by night
	WindSpeed     float64 `json:"wind_speed"`     // mph or km/h
	WindDirection float64 `json:"wind_direction"` // degrees the wind comes from
	UV            float64 `json:"uv"`             // UV index
}

// dayAnswer is one row of the daily forecast.
type dayAnswer struct {
	Date    string  `json:"date"`    // e.g. 2026-12-08
	Code    int     `json:"code"`    // WMO weather code
	Min     float64 `json:"min"`     // low temperature
	Max     float64 `json:"max"`     // high temperature
	Sunrise string  `json:"sunrise"` // local time, e.g. 2026-12-08T07:07
	Sunset  string  `json:"sunset"`  // local time
}

// hourAnswer is one row of the hourly forecast.
type hourAnswer struct {
	Time        string  `json:"time"`        // local time, e.g. 2026-12-08T14:00
	Code        int     `json:"code"`        // WMO weather code
	Temperature float64 `json:"temperature"` // air temperature
}

// usUnitCountries get °F, mph and feet: the United States and its territories.
var usUnitCountries = map[string]bool{"US": true, "PR": true, "GU": true, "VI": true, "AS": true, "MP": true, "UM": true}

// usStates maps postal abbreviations to the state names Open-Meteo uses, so "Springfield, MA" works.
var usStates = map[string]string{
	"AL": "Alabama", "AK": "Alaska", "AZ": "Arizona", "AR": "Arkansas", "CA": "California",
	"CO": "Colorado", "CT": "Connecticut", "DE": "Delaware", "DC": "District of Columbia", "FL": "Florida",
	"GA": "Georgia", "HI": "Hawaii", "ID": "Idaho", "IL": "Illinois", "IN": "Indiana",
	"IA": "Iowa", "KS": "Kansas", "KY": "Kentucky", "LA": "Louisiana", "ME": "Maine",
	"MD": "Maryland", "MA": "Massachusetts", "MI": "Michigan", "MN": "Minnesota", "MS": "Mississippi",
	"MO": "Missouri", "MT": "Montana", "NE": "Nebraska", "NV": "Nevada", "NH": "New Hampshire",
	"NJ": "New Jersey", "NM": "New Mexico", "NY": "New York", "NC": "North Carolina", "ND": "North Dakota",
	"OH": "Ohio", "OK": "Oklahoma", "OR": "Oregon", "PA": "Pennsylvania", "RI": "Rhode Island",
	"SC": "South Carolina", "SD": "South Dakota", "TN": "Tennessee", "TX": "Texas", "UT": "Utah",
	"VT": "Vermont", "VA": "Virginia", "WA": "Washington", "WV": "West Virginia", "WI": "Wisconsin",
	"WY": "Wyoming",
}

// getWeather answers GET /api/weather (IP guess) and GET /api/weather?place=… (typed place).
func (a *app) getWeather(ctx context.Context, req events.LambdaFunctionURLRequest) events.LambdaFunctionURLResponse {
	place := strings.TrimSpace(req.QueryStringParameters["place"]) // the typed place; empty means use the IP guess
	var s spot                                                     // where to forecast
	if place == "" {                                               // no place typed
		var ok bool                     // set by viewerSpot
		s, ok = viewerSpot(req.Headers) // CloudFront's guess from the viewer's IP
		if !ok {                        // CloudFront sent no usable coordinates
			return reply(404, errBody("location unknown")) // the page asks for a place instead
		}
	} else { // a place was typed
		if !validPlace(place) { // too long or odd characters
			return reply(400, errBody("bad place")) // 400, without echoing it back
		}
		found, ok, err := a.weather.find(ctx, place) // look the name up
		if err != nil {                              // Open-Meteo failed or timed out
			return upstreamFailed("geocode", err) // 502
		}
		if !ok { // no match
			return reply(404, errBody("place not found")) // 404
		}
		s = found // the match
	}
	ans, err := a.weather.forecastFor(ctx, s) // the forecast for that spot
	if err != nil {                           // Open-Meteo failed, timed out or sent something malformed
		return upstreamFailed("forecast", err) // 502
	}
	body, _ := json.Marshal(ans)    // can't fail: strings, numbers and slices
	return reply(200, string(body)) // 200 with the weather
}

// validPlace: valid UTF-8, at most maxPlace bytes, letters and place-name punctuation only.
func validPlace(s string) bool {
	if len(s) > maxPlace || !utf8.ValidString(s) { // too long or broken encoding
		return false // reject
	}
	for _, r := range s { // each character
		if !unicode.IsLetter(r) && !unicode.IsMark(r) && !strings.ContainsRune(" ,.-'", r) { // not a letter, accent, or space , . - '
			return false // reject
		}
	}
	return true // every character is allowed
}

// viewerSpot builds a spot from CloudFront's location headers (lowercase, as Lambda delivers them).
func viewerSpot(h map[string]string) (spot, bool) {
	lat, err1 := strconv.ParseFloat(h["cloudfront-viewer-latitude"], 64)                 // e.g. 34.22830
	lon, err2 := strconv.ParseFloat(h["cloudfront-viewer-longitude"], 64)                // e.g. -118.53620
	if err1 != nil || err2 != nil || !(math.Abs(lat) <= 90) || !(math.Abs(lon) <= 180) { // missing, not numbers, NaN, or off the globe
		return spot{}, false // no IP guess
	}
	parts := []string{ // the name, from most to least specific; unusable parts are skipped
		headerName(h["cloudfront-viewer-city"]),                // e.g. Northridge
		headerName(h["cloudfront-viewer-country-region-name"]), // e.g. California
		headerName(h["cloudfront-viewer-country-name"]),        // e.g. United States
	}
	label := joinNames(parts...) // "Northridge, California, United States"
	if label == "" {             // no usable name at all
		label = "Your area" // still show the weather
	}
	country := h["cloudfront-viewer-country"] // e.g. US
	if len(country) != 2 {                    // missing or malformed
		country = "" // metric
	}
	return spot{lat: lat, lon: lon, label: label, country: country, approximate: true}, true // an approximate spot
}

// headerName returns a location header value if it looks like a place name, or "".
func headerName(v string) string {
	v = strings.TrimSpace(v)                            // ignore stray spaces
	if v == "" || len(v) > 64 || !utf8.ValidString(v) { // missing, too long, or broken encoding
		return "" // unusable
	}
	for _, r := range v { // each character
		if !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" -.'()", r) { // not a letter, accent, digit or place-name punctuation
			return "" // unusable
		}
	}
	return v // usable as-is
}

// joinNames joins the non-empty names with ", ", skipping a name equal to the one before it.
func joinNames(names ...string) string {
	var out []string          // the names kept
	for _, n := range names { // each name in order
		if n != "" && (len(out) == 0 || !strings.EqualFold(out[len(out)-1], n)) { // non-empty and not a repeat, e.g. "Berlin, Berlin"
			out = append(out, n) // keep it
		}
	}
	return strings.Join(out, ", ") // e.g. Berlin, Land Berlin, Germany
}

// geoResult is the part of one geocoding match that is used.
type geoResult struct {
	Name        string  `json:"name"`         // e.g. Springfield
	Admin1      string  `json:"admin1"`       // state or region, e.g. Illinois
	Country     string  `json:"country"`      // e.g. United States
	CountryCode string  `json:"country_code"` // e.g. US
	Latitude    float64 `json:"latitude"`     // degrees
	Longitude   float64 `json:"longitude"`    // degrees
}

// find looks a place up. "Name" takes the first (most relevant) match; "Name, Qualifier"
// takes the first match whose state, region, country or country code fits the qualifier.
func (o *openMeteo) find(ctx context.Context, place string) (spot, bool, error) {
	name, qualifier, _ := strings.Cut(place, ",")                           // "Springfield, MA" → "Springfield", " MA"
	name, qualifier = strings.TrimSpace(name), strings.TrimSpace(qualifier) // drop spaces around each part
	if len(name) < 2 {                                                      // Open-Meteo needs at least 2 characters
		return spot{}, false, nil // treated as no match
	}
	q := url.Values{ // the search
		"name":     {name},   // the place name only; the qualifier is matched below
		"count":    {"10"},   // enough matches to find "Springfield, MA" among the Springfields
		"language": {"en"},   // English names
		"format":   {"json"}, // JSON answer
	}
	var res struct { // the part of the answer that is used
		Results []geoResult `json:"results"` // missing when nothing matched
	}
	if err := o.getJSON(ctx, o.geocode+"?"+q.Encode(), &res); err != nil { // call Open-Meteo
		return spot{}, false, err // Open-Meteo failed
	}
	for _, r := range res.Results { // most relevant first
		if qualifier == "" || fits(qualifier, r) { // no qualifier, or this match fits it
			return spot{ // the match as a spot
				lat:     r.Latitude,                             // its latitude
				lon:     r.Longitude,                            // its longitude
				label:   joinNames(r.Name, r.Admin1, r.Country), // "Springfield, Massachusetts, United States"
				country: r.CountryCode,                          // picks the units
			}, true, nil // found
		}
	}
	return spot{}, false, nil // nothing matched
}

// fits reports whether a qualifier names a match's state or region, country, country code, or US state abbreviation.
func fits(qualifier string, r geoResult) bool {
	if strings.EqualFold(qualifier, r.Admin1) || strings.EqualFold(qualifier, r.Country) || strings.EqualFold(qualifier, r.CountryCode) { // "Illinois", "Germany", "DE"
		return true // names the state, country or code
	}
	state, ok := usStates[strings.ToUpper(qualifier)]       // "MA" → "Massachusetts"
	return ok && r.CountryCode == "US" && state == r.Admin1 // a US state abbreviation for this match's state
}

// forecastResponse is the part of Open-Meteo's forecast answer that is used.
type forecastResponse struct {
	Timezone  string   `json:"timezone"`           // IANA name
	UTCOffset int      `json:"utc_offset_seconds"` // offset in seconds
	Elevation float64  `json:"elevation"`          // metres
	Current   struct { // conditions now
		Temperature   float64 `json:"temperature_2m"`       // air temperature
		Apparent      float64 `json:"apparent_temperature"` // feels-like temperature
		Code          int     `json:"weather_code"`         // WMO weather code
		IsDay         int     `json:"is_day"`               // 1 by day, 0 by night
		WindSpeed     float64 `json:"wind_speed_10m"`       // wind speed
		WindDirection float64 `json:"wind_direction_10m"`   // wind direction in degrees
		UV            float64 `json:"uv_index"`             // UV index
	} `json:"current"` // the "current" object
	Hourly struct { // parallel lists, one entry per hour
		Time        []string  `json:"time"`           // local times, one per hour
		Temperature []float64 `json:"temperature_2m"` // air temperature per hour
		Code        []int     `json:"weather_code"`   // WMO code per hour
	} `json:"hourly"` // the "hourly" object
	Daily struct { // parallel lists, one entry per day
		Time    []string  `json:"time"`               // dates, one per day
		Code    []int     `json:"weather_code"`       // WMO code per day
		Min     []float64 `json:"temperature_2m_min"` // low temperature per day
		Max     []float64 `json:"temperature_2m_max"` // high temperature per day
		Sunrise []string  `json:"sunrise"`            // sunrise per day, local time
		Sunset  []string  `json:"sunset"`             // sunset per day, local time
	} `json:"daily"` // the "daily" object
}

// forecastFor fetches the forecast for a spot and trims it to the page's fields.
func (o *openMeteo) forecastFor(ctx context.Context, s spot) (weatherAnswer, error) {
	us := usUnitCountries[s.country] // °F, mph, feet?
	q := url.Values{                 // the forecast request
		"latitude":       {coord(s.lat)},                                                                                         // rounded to 2 decimals (about 1 km)
		"longitude":      {coord(s.lon)},                                                                                         // rounded to 2 decimals
		"current":        {"temperature_2m,apparent_temperature,weather_code,is_day,wind_speed_10m,wind_direction_10m,uv_index"}, // the current-conditions fields
		"hourly":         {"temperature_2m,weather_code"},                                                                        // the hourly fields
		"daily":          {"weather_code,temperature_2m_min,temperature_2m_max,sunrise,sunset"},                                  // the daily fields
		"timezone":       {"auto"},                                                                                               // times in the place's own time zone
		"forecast_days":  {"7"},                                                                                                  // today and six more
		"forecast_hours": {"24"},                                                                                                 // 24 hours from the current hour
	}
	if us { // US units
		q.Set("temperature_unit", "fahrenheit") // °F instead of °C
		q.Set("wind_speed_unit", "mph")         // mph instead of km/h
	}
	var f forecastResponse                                                // the decoded answer
	if err := o.getJSON(ctx, o.forecast+"?"+q.Encode(), &f); err != nil { // call Open-Meteo
		return weatherAnswer{}, err // Open-Meteo failed or sent bad JSON
	}
	d, h := f.Daily, f.Hourly                                      // shorter names for the two lists
	if len(d.Time) == 0 || len(h.Time) == 0 || f.Timezone == "" || // empty answer
		len(d.Code) != len(d.Time) || len(d.Min) != len(d.Time) || len(d.Max) != len(d.Time) || // daily lists out of step
		len(d.Sunrise) != len(d.Time) || len(d.Sunset) != len(d.Time) || // daily lists out of step (sunrise, sunset)
		len(h.Code) != len(h.Time) || len(h.Temperature) != len(h.Time) { // hourly lists out of step
		return weatherAnswer{}, errors.New("malformed forecast") // never index past the end of a list
	}
	ans := weatherAnswer{ // the page's answer
		Place:       s.label,       // place name
		Approximate: s.approximate, // from the IP or typed
		Units:       "metric",      // changed below for US places
		Timezone:    f.Timezone,    // IANA time zone
		UTCOffset:   f.UTCOffset,   // offset from GMT
		Elevation:   f.Elevation,   // metres
		Current: currentAnswer{ // conditions now
			Temperature:   f.Current.Temperature,   // air temperature
			Apparent:      f.Current.Apparent,      // feels-like temperature
			Code:          f.Current.Code,          // WMO weather code
			IsDay:         f.Current.IsDay,         // 1 by day, 0 by night
			WindSpeed:     f.Current.WindSpeed,     // wind speed
			WindDirection: f.Current.WindDirection, // wind direction
			UV:            f.Current.UV,            // UV index
		},
		Daily:  make([]dayAnswer, len(d.Time)),  // one row per day
		Hourly: make([]hourAnswer, len(h.Time)), // one row per hour
	}
	if us { // US units
		ans.Units = "us"                                       // the page shows °F, mph, ft
		ans.Elevation = math.Round(f.Elevation * metresToFeet) // Open-Meteo gives metres only
	}
	for i := range d.Time { // turn the parallel lists into rows
		ans.Daily[i] = dayAnswer{Date: d.Time[i], Code: d.Code[i], Min: d.Min[i], Max: d.Max[i], Sunrise: d.Sunrise[i], Sunset: d.Sunset[i]} // one daily row
	}
	for i := range h.Time { // each hour
		ans.Hourly[i] = hourAnswer{Time: h.Time[i], Code: h.Code[i], Temperature: h.Temperature[i]} // one hourly row
	}
	return ans, nil // the trimmed answer
}

// coord formats a coordinate to 2 decimals, about 1 km: finer than the forecast grid needs.
func coord(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', 2, 64) // e.g. 34.228301 → "34.23"
}

// getJSON GETs a URL and decodes its JSON into out. Errors never include the URL,
// which holds the place name or coordinates.
func (o *openMeteo) getJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil) // stops early if the Lambda request is cancelled
	if err != nil {                                                          // can't happen for the URLs built here
		return errors.New("bad request URL") // stop here
	}
	req.Header.Set("User-Agent", "footprintz.fyi weather") // identifies the caller to Open-Meteo
	resp, err := o.client.Do(req)                          // send it (2 s timeout)
	if err != nil {                                        // no answer at all
		var ue *url.Error        // the client's error type
		if errors.As(err, &ue) { // the client wraps errors with the full URL
			return ue.Err // keep only the cause, e.g. a timeout
		}
		return err // any other error
	}
	defer resp.Body.Close()               // free the connection for reuse
	if resp.StatusCode != http.StatusOK { // anything but 200
		io.Copy(io.Discard, io.LimitReader(resp.Body, maxUpstream)) // drain it so the connection can be reused
		return fmt.Errorf("status %d", resp.StatusCode)             // e.g. status 429 when over the daily limit
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxUpstream)).Decode(out) // at most 1 MB
}

// upstreamFailed logs which Open-Meteo call failed and why, and answers 502.
func upstreamFailed(step string, err error) events.LambdaFunctionURLResponse {
	log.Printf("weather %s: %v", step, err)                   // e.g. "weather forecast: status 429"; no place or coordinates
	return reply(502, errBody("weather service unavailable")) // 502: the service behind us failed
}
