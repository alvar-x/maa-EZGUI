package doctor

import (
	"encoding/json"
	"fmt"
	"io"
)

type Check struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Status   string `json:"status"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

type Report []Check

const (
	pass = "pass"
	warn = "warn"
	fail = "fail"
)

func (r Report) Failed() bool {
	for _, item := range r {
		if item.Status == fail {
			return true
		}
	}
	return false
}

func (r Report) Write(w io.Writer, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(r)
	}
	if format != "text" && format != "markdown" {
		return fmt.Errorf("format must be text, markdown or json")
	}
	if format == "markdown" {
		fmt.Fprintln(w, "### maa-ezgui doctor\n\n```text")
	}
	last := ""
	for _, c := range r {
		if last != c.Category {
			fmt.Fprintf(w, "[%s]\n", c.Category)
			last = c.Category
		}
		fmt.Fprintf(w, "  %-4s  %s: %s", c.Status, c.ID, c.Summary)
		if c.Detail != "" {
			fmt.Fprintf(w, " (%s)", c.Detail)
		}
		fmt.Fprintln(w)
		if c.Hint != "" {
			fmt.Fprintln(w, "        ", c.Hint)
		}
	}
	if format == "markdown" {
		fmt.Fprintln(w, "```")
	}
	return nil
}
