package record

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type harPair struct{ Name, Value string }

type harFile struct {
	Log struct{ Entries []harEntry }
}

type harEntry struct {
	StartedDateTime string
	Request         struct {
		Method, URL string
		Headers     []harPair
		PostData    *struct {
			MimeType, Text string
			Params         []harPair
		}
	}
	Response struct {
		Status  int
		Headers []harPair
		Content struct{ Text, Encoding, MimeType string }
	}
}

// ReadHAR reads the requests a browser exported. A page talks to several hosts,
// host picks one. Without it the one with the most API calls is taken.
func ReadHAR(data []byte, host string) (all []Exchange, chosen string, err error) {
	var har harFile
	if err := json.Unmarshal(data, &har); err != nil {
		return nil, "", fmt.Errorf("not a HAR file: %w", err)
	}
	header := func(pairs []harPair) http.Header {
		h := http.Header{}
		for _, p := range pairs {
			if p.Name != "" && p.Name[0] != ':' { // HTTP/2 pseudo headers
				h.Add(p.Name, p.Value)
			}
		}
		return h
	}
	type found struct {
		host string
		Exchange
	}
	var entries []found
	score := map[string]int{}
	slices.SortStableFunc(har.Log.Entries, func(a, b harEntry) int { return strings.Compare(a.StartedDateTime, b.StartedDateTime) })
	for _, in := range har.Log.Entries {
		u, err := url.Parse(in.Request.URL)
		if err != nil || u.Host == "" {
			continue
		}
		e := Exchange{
			Method: in.Request.Method, URL: &url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery},
			RequestHeader: header(in.Request.Headers), Status: in.Response.Status, ResponseHeader: header(in.Response.Headers),
			ResponseBody: []byte(in.Response.Content.Text),
		}
		if in.Response.Content.Encoding == "base64" {
			if body, err := base64.StdEncoding.DecodeString(in.Response.Content.Text); err == nil {
				e.ResponseBody = body
			}
		}
		if e.ResponseHeader.Get("Content-Type") == "" {
			e.ResponseHeader.Set("Content-Type", in.Response.Content.MimeType)
		}
		if post := in.Request.PostData; post != nil {
			e.RequestBody = []byte(post.Text)
			if post.Text == "" && len(post.Params) > 0 {
				form := url.Values{}
				for _, p := range post.Params {
					form.Add(p.Name, p.Value)
				}
				e.RequestBody = []byte(form.Encode())
			}
			if e.RequestHeader.Get("Content-Type") == "" {
				e.RequestHeader.Set("Content-Type", post.MimeType)
			}
		}
		if relevant(e) {
			score[u.Host]++
			if isJSON(e.ResponseHeader) || e.Method != http.MethodGet {
				score[u.Host] += 10
			}
		}
		entries = append(entries, found{u.Host, e})
	}
	if host == "" {
		for h, n := range score {
			if host == "" || n > score[host] || n == score[host] && h < host {
				host = h
			}
		}
	}
	for _, e := range entries {
		if e.host == host {
			all = append(all, e.Exchange)
		}
	}
	if len(all) == 0 {
		return nil, host, errors.New("the HAR file has no request to that host")
	}
	return all, host, nil
}
