package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
)

var browserServerName = regexp.MustCompile("^[A-Za-z0-9_.-]{1,100}$")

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

// Detail keeps the prompt stable when encoding/json compacts Params in transit.
func (b BrowserCall) Detail() string {
	var out bytes.Buffer
	fmt.Fprintf(&out, "MCP=%s\ntool=%s\nargs=", b.Server, b.Tool)
	if json.Compact(&out, b.Params) != nil {
		return ""
	}
	if b.Message != "" {
		fmt.Fprintf(&out, "\nmessage=%q", b.Message)
	}
	return out.String()
}

// Reusable allows only exact argument shapes. In particular, a snapshot may
// write to disk when given a filename, and opening a tab may navigate.
func (b BrowserCall) Reusable() bool {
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
	switch b.Tool {
	case "browser_snapshot":
		return len(args) == 0 || (len(args) == 1 && nonnegative("depth"))
	case "browser_tabs":
		var action string
		if json.Unmarshal(args["action"], &action) != nil {
			return false
		}
		return (action == "list" && len(args) == 1) ||
			(action == "select" && len(args) == 2 && nonnegative("index"))
	}
	return false
}
