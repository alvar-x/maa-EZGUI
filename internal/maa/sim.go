package maa

import (
	"context"
	"errors"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/pelletier/go-toml/v2"
)

type SimConfig struct {
	StepDelay   time.Duration
	FailOrdinal int
}

type SimExecutor struct{ cfg SimConfig }

var _ domain.MAAExecutor = (*SimExecutor)(nil)

func NewSimExecutor(cfg SimConfig) *SimExecutor { return &SimExecutor{cfg} }

func (*SimExecutor) ActiveBundleID(ctx context.Context) (string, error) { return "sim", ctx.Err() }

func (*SimExecutor) DryRun(ctx context.Context, content string) (string, error) {
	var config map[string]any
	if err := toml.Unmarshal([]byte(content), &config); err != nil {
		return "", err
	}
	return "simulated dry run", ctx.Err()
}

func (executor *SimExecutor) Run(ctx context.Context, req domain.ExecutionRequest, emit func(domain.StepEvent)) (domain.ExecutionOutcome, error) {
	var outcome domain.ExecutionOutcome
	if req.DryRunOnly {
		text, err := executor.DryRun(ctx, req.Compiled.TOML)
		outcome.SummaryText = text
		return outcome, err
	}
	parser := NewStepParser(req.Compiled.Steps, emit)
	var err error
	for _, step := range req.Compiled.Steps {
		if err = ctx.Err(); err != nil {
			break
		}
		parser.Consume(step.MAAType + " Start")
		select {
		case <-ctx.Done():
		case <-time.After(executor.cfg.StepDelay):
		}
		if err = ctx.Err(); err != nil {
			parser.Consume(step.MAAType + " Stopped")
			break
		}
		if executor.cfg.FailOrdinal > 0 && step.Ordinal == executor.cfg.FailOrdinal {
			parser.Consume(step.MAAType + " Error")
			err = errors.New("simulated step failure")
			break
		}
		parser.Consume(step.MAAType + " Completed")
	}
	outcome = parser.Outcome()
	for index := range outcome.StepResults {
		outcome.StepResults[index].AttemptID = req.AttemptID
	}
	if err != nil {
		outcome.ExitCode = 1
		outcome.FailureClass = "simulated"
	}
	return outcome, err
}
