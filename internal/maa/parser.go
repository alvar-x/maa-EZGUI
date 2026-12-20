package maa

import (
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

var ansi = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)
var stepLine = regexp.MustCompile(`(?:^|\s)([A-Za-z][A-Za-z0-9_]*)\s+(Start|Completed|Error|Stopped)$`)
var summaryFailure = regexp.MustCompile(`(?i)\b(?:failed|errors?)\s*[:=]\s*[1-9]\d*\b`)

type StepParser struct {
	mu      sync.Mutex
	cursor  int
	outcome domain.ExecutionOutcome
	emit    func(domain.StepEvent)
}

func NewStepParser(steps []domain.CompiledStep, emit func(domain.StepEvent)) *StepParser {
	parser := &StepParser{emit: emit}
	parser.outcome.DegradedParse = len(steps) == 0
	for _, step := range steps {
		parser.outcome.StepResults = append(parser.outcome.StepResults, domain.StepResult{Ordinal: step.Ordinal, StepInstanceID: step.StepInstanceID, TaskType: step.MAAType, DisplayName: step.DisplayName, Status: domain.StepPending, Confidence: domain.ConfidenceHigh})
	}
	return parser
}

func (parser *StepParser) Consume(line string) {
	line = strings.TrimSpace(ansi.ReplaceAllString(line, ""))
	parser.mu.Lock()
	defer parser.mu.Unlock()
	outcome := &parser.outcome
	now := time.Now().UnixMilli()
	event := domain.StepEvent{Kind: domain.StepEventLogLine, Line: line, Timestamp: now, Confidence: domain.ConfidenceHigh}
	if strings.Contains(line, "Task Summary") || outcome.SummaryText != "" {
		if len(outcome.SummaryText) < 32768 {
			outcome.SummaryText += line + "\n"
		}
		if summaryFailure.MatchString(line) {
			outcome.FailureClass = "task_summary"
		}
	}
	match := stepLine.FindStringSubmatch(line)
	if match != nil {
		kind := domain.StepEventKind(strings.ToLower(match[2]))
		if kind == domain.StepEventError || kind == domain.StepEventStopped {
			outcome.ErrorCnt++
		}
		if parser.cursor >= len(outcome.StepResults) || outcome.StepResults[parser.cursor].TaskType != match[1] || (kind == domain.StepEventStart) != (outcome.StepResults[parser.cursor].Status == domain.StepPending) {
			outcome.DegradedParse = true
		}
		if !outcome.DegradedParse {
			step := &outcome.StepResults[parser.cursor]
			event.Kind, event.Ordinal, event.TaskType = kind, step.Ordinal, step.TaskType
			switch kind {
			case domain.StepEventStart:
				step.Status, step.StartedAt = domain.StepRunning, &now
			case domain.StepEventCompleted:
				step.Status = domain.StepSucceeded
				outcome.CompletedCnt++
			case domain.StepEventError:
				step.Status = domain.StepFailed
			case domain.StepEventStopped:
				step.Status = domain.StepStopped
			}
			if kind != domain.StepEventStart {
				step.FinishedAt = &now
				parser.cursor++
			}
		}
	}
	if outcome.DegradedParse {
		event.Confidence = domain.ConfidenceDegraded
	}
	if parser.emit != nil {
		log := event
		log.Kind = domain.StepEventLogLine
		parser.emit(log)
		if event.Kind != domain.StepEventLogLine {
			parser.emit(event)
		}
	}
}

func (parser *StepParser) Outcome() domain.ExecutionOutcome {
	parser.mu.Lock()
	defer parser.mu.Unlock()
	outcome := parser.outcome
	outcome.StepResults = slices.Clone(outcome.StepResults)
	for index := parser.cursor; index < len(outcome.StepResults); index++ {
		outcome.DegradedParse = true
		step := &outcome.StepResults[index]
		step.Confidence, step.Status = domain.ConfidenceDegraded, domain.StepUnknown
	}
	return outcome
}
