package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"golang.org/x/crypto/x509roots/fallback/bundle"
)

// Client posts progress to syncProgress.
type Client struct {
	Endpoint string
	Token    string
	HTTP     *http.Client
}

// NewClient trusts the certificates built into this program, not the Kobo's:
// a Kobo's store of them is as old as its firmware.
func NewClient(endpoint, token string) *Client {
	pool := x509.NewCertPool()
	for r := range bundle.Roots() {
		cert, err := x509.ParseCertificate(r.Certificate)
		if err != nil {
			continue
		}
		pool.AddCertWithConstraint(cert, r.Constraint)
	}
	return &Client{
		Endpoint: endpoint,
		Token:    token,
		HTTP: &http.Client{
			Timeout:   30 * time.Second,
			Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}},
		},
	}
}

// Push sends one book's position.
func (c *Client) Push(b Book) Result {
	body := map[string]any{"title": b.Title, "percent": b.Percent}
	if b.Author != "" {
		body["author"] = b.Author
	}
	// Kobo often leaves a finished book short of 100%: said, so that
	// paperbackd does not start a copy you own on a read already done.
	if b.Finished {
		body["finished"] = true
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", c.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return Result{Title: b.Title, Percent: b.Percent, Outcome: Failed, Detail: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return Result{Title: b.Title, Percent: b.Percent, Outcome: Failed, Detail: "no connection"}
	}
	defer res.Body.Close()
	var answer struct {
		Saved *bool  `json:"saved"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&answer)
	r := Result{Title: b.Title, Percent: b.Percent, Outcome: Classify(res.StatusCode, answer.Saved)}
	if r.Outcome == Failed {
		r.Detail = fmt.Sprintf("%d", res.StatusCode)
	}
	return r
}
