package teamsbot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestConnector_SendAndUpdate(t *testing.T) {
	var tokens atomic.Int32
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("client_id") != testAppID ||
			r.PostForm.Get("client_secret") != "pw" || r.PostForm.Get("scope") != "https://api.botframework.com/.default" {
			t.Errorf("unexpected token request: %v", r.PostForm)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		tokens.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "bot-token", "expires_in": 3600})
	}))
	defer login.Close()

	var got []string
	connector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bot-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		got = append(got, r.Method+" "+r.URL.EscapedPath())
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "act-1"})
	}))
	defer connector.Close()

	c := &Connector{AppID: testAppID, AppPassword: "pw", TokenURL: login.URL, Client: connector.Client()}
	id, err := c.Send(context.Background(), connector.URL+"/emea/", "19:abc@thread.tacv2", map[string]any{"type": "message"})
	if err != nil || id != "act-1" {
		t.Fatalf("send: %q %v", id, err)
	}
	if err := c.Update(context.Background(), connector.URL+"/emea", "19:abc@thread.tacv2", "act-1", map[string]any{"type": "message"}); err != nil {
		t.Fatal(err)
	}
	if tokens.Load() != 1 {
		t.Fatalf("token fetched %d times, want once (cached)", tokens.Load())
	}
	want := []string{"POST /emea/v3/conversations/19:abc@thread.tacv2/activities", "PUT /emea/v3/conversations/19:abc@thread.tacv2/activities/act-1"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestConnector_RefusesPlainHTTPServiceURL(t *testing.T) {
	c := &Connector{AppID: testAppID, AppPassword: "pw", TokenURL: "http://127.0.0.1:1/never"}
	if _, err := c.Send(context.Background(), "http://smba.example/", "19:abc", map[string]any{}); err == nil {
		t.Fatal("the access token must never go over plain HTTP")
	}
}

func TestTokenURL(t *testing.T) {
	if got := TokenURL(""); got != "https://login.microsoftonline.com/botframework.com/oauth2/v2.0/token" {
		t.Fatal(got)
	}
	if got := TokenURL("tid"); got != "https://login.microsoftonline.com/tid/oauth2/v2.0/token" {
		t.Fatal(got)
	}
}
