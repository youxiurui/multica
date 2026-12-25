package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var browserServerName = regexp.MustCompile("^[A-Za-z0-9_.-]{1,100}$")
var browserElementRef = regexp.MustCompile(`^(?:f[0-9]+)?e[0-9]+$`)
var browserCredential = regexp.MustCompile(`(?i)(?:token|pass(?:word|wd)?|secret|key|cookie|authorization|signature|sig|session[_-]?id|code)\s*[:=]`)

func ValidBrowserServerName(name string) bool {
	return browserServerName.MatchString(name)
}

// BrowserCall accompanies the one-shot detail only for calls eligible for reuse.
// Both peers validate the original arguments. Message is for display only.
type BrowserCall struct {
	Server  string          `json:"server"`
	Tool    string          `json:"tool"`
	Params  json.RawMessage `json:"params"`
	Message string          `json:"message,omitempty"`
}

// Match encoding/json's compacting and HTML escaping of RawMessage in transit.
func (b BrowserCall) Detail() string {
	params, err := json.Marshal(b.Params)
	if err != nil || len(b.Params) == 0 {
		return ""
	}
	detail := fmt.Sprintf("MCP=%s\ntool=%s\nargs=%s", b.Server, b.Tool, params)
	if b.Message != "" {
		detail += fmt.Sprintf("\nmessage=%q", b.Message)
	}
	return detail
}

// Reusable is the read-only scope. A snapshot with a filename writes to disk.
func (b BrowserCall) Reusable() bool {
	return b.allowed(false)
}

// Automatable also allows navigation and interactions under an explicit grant.
// A click can change state regardless of the element's description.
func (b BrowserCall) Automatable() bool {
	return b.allowed(true)
}

func (b BrowserCall) allowed(automate bool) bool {
	if !ValidBrowserServerName(b.Server) || !json.Valid(b.Params) {
		return false
	}
	// Reading keys individually catches duplicates that Unmarshal would merge.
	dec := json.NewDecoder(bytes.NewReader(b.Params))
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return false
	}
	args := make(map[string]json.RawMessage)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		var value json.RawMessage
		if err != nil || !ok || args[name] != nil || dec.Decode(&value) != nil {
			return false
		}
		args[name] = value
	}
	nonnegative := func(key string) bool {
		_, err := strconv.ParseUint(string(args[key]), 10, 32)
		return err == nil
	}
	text := func(key string) string {
		var s string
		if json.Unmarshal(args[key], &s) != nil || strings.TrimSpace(s) == "" || browserCredential.MatchString(s) {
			return ""
		}
		return s
	}
	switch b.Tool {
	case "browser_snapshot":
		return len(args) == 0 || (len(args) == 1 && nonnegative("depth"))
	case "browser_tabs":
		switch text("action") {
		case "list":
			return len(args) == 1
		case "select":
			return len(args) == 2 && nonnegative("index")
		case "new":
			return automate && (len(args) == 1 || (len(args) == 2 && ValidBrowserHTTPURL(text("url"))))
		}
	}
	if !automate {
		return false
	}
	switch b.Tool {
	case "browser_navigate":
		return len(args) == 1 && ValidBrowserHTTPURL(text("url"))
	case "browser_navigate_back":
		return len(args) == 0
	case "browser_click", "browser_hover":
		// Only snapshot references, never arbitrary locators or modifiers.
		return (len(args) == 1 || (len(args) == 2 && text("element") != "")) &&
			(browserElementRef.MatchString(text("target")) || browserElementRef.MatchString(text("ref")))
	case "browser_find":
		return len(args) == 1 && (text("query") != "" || text("text") != "")
	case "browser_wait_for":
		seconds, err := strconv.ParseFloat(string(args["time"]), 64)
		return len(args) == 1 && (text("text") != "" || text("textGone") != "" ||
			(err == nil && seconds > 0 && seconds <= 60))
	}
	return false
}

// ValidBrowserHTTPURL excludes credentials and executable URL schemes
// before a navigation request can be relayed to the private chat.
func ValidBrowserHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.Contains(raw, `\`) {
		return false
	}
	decoded, err := url.QueryUnescape(raw)
	return err == nil && !browserCredential.MatchString(decoded)
}
