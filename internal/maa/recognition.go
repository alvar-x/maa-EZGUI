package maa

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// RecognitionLog contains the last completed results in one CLI stream.
type RecognitionLog struct {
	Depot     map[string]int
	Operators []json.RawMessage
	Tags      []string
}

// maa-cli 0.7.8 prints pretty JSON for every page. Only publish a final
// callback, and bound memory even for a malformed or still-growing log.
func ParseRecognition(reader io.Reader) RecognitionLog {
	var out RecognitionLog
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(nil, 4<<20)
	var block bytes.Buffer
	for scanner.Scan() {
		line := scanner.Text()
		if tags, ok := strings.CutPrefix(line, "RecruitResult: "); ok {
			tags = strings.TrimLeft(tags, "★ ")
			if tags != "" && tags != "none" {
				out.Tags = strings.Split(tags, ", ")
			}
		}
		if body, ok := strings.CutPrefix(line, "Depot: "); ok {
			block.Reset()
			line = body
		} else if body, ok := strings.CutPrefix(line, "OperBox: "); ok {
			block.Reset()
			line = body
		} else if block.Len() == 0 {
			continue
		}
		block.WriteString(line)
		if block.Len() > 4<<20 {
			block.Reset()
			continue
		}
		if line != "}" && !(strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}")) {
			continue
		}
		var msg struct {
			What    string
			Details struct {
				Done bool
				Data string
				Own  []json.RawMessage `json:"own_opers"`
			}
		}
		err := json.Unmarshal(block.Bytes(), &msg)
		block.Reset()
		if err != nil || !msg.Details.Done {
			continue
		}
		switch msg.What {
		case "DepotInfo":
			var items map[string]int
			if json.Unmarshal([]byte(msg.Details.Data), &items) == nil {
				out.Depot = items
			}
		case "OperBoxInfo":
			out.Operators = msg.Details.Own
		}
	}
	return out
}
