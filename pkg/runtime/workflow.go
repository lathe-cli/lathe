package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

type WorkflowResult struct {
	Status string               `json:"status"`
	Steps  []WorkflowStepResult `json:"steps"`
}

type WorkflowStepResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type WorkflowError struct {
	StepID string
	Err    error
	Result WorkflowResult
}

func (e *WorkflowError) Error() string {
	return fmt.Sprintf("workflow step %q failed: %v", e.StepID, e.Err)
}

func (e *WorkflowError) Unwrap() error {
	return e.Err
}

func BuildWorkflows(root *cobra.Command, specs []WorkflowSpec) error {
	blocked := map[string]bool{}
	for _, name := range groupCollisionNames(root) {
		blocked[name] = true
	}
	for _, spec := range specs {
		if err := validateParamFlagsForCommand(root, spec.Params); err != nil {
			return fmt.Errorf("workflow command %q: %w", spec.Use, err)
		}
		if blocked[spec.Use] || spec.Use == completionRootName {
			return fmt.Errorf("workflow command %q conflicts with existing root command", spec.Use)
		}
		for _, alias := range spec.Aliases {
			if blocked[alias] || alias == completionRootName {
				return fmt.Errorf("workflow command %q alias %q conflicts with existing root command", spec.Use, alias)
			}
		}
	}
	if len(specs) > 0 {
		AttachCapability(root, CapabilityWorkflowDSL)
	}
	for _, spec := range specs {
		cmd := buildWorkflowCmd(spec)
		attachCatalogWorkflowCommand(cmd, spec)
		root.AddCommand(cmd)
	}
	return nil
}

func buildWorkflowCmd(spec WorkflowSpec) *cobra.Command {
	vals := make(map[string]any, len(spec.Params))
	cmd := &cobra.Command{
		Use:     spec.Use,
		Aliases: spec.Aliases,
		Short:   spec.Short,
		Long:    spec.Long,
		Example: spec.Example,
		Hidden:  spec.Hidden,
		Args:    UsageArgs(cobra.NoArgs),
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			if err := cmd.ValidateRequiredFlags(); err != nil {
				return UsageError(cmd, WithUsageDetail(err, requiredFlagsDetail(cmd)))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			format, _ := cmd.Root().PersistentFlags().GetString("output")
			if _, ok := lookupFormatter(format); !ok {
				return UsageError(cmd, InvalidOutputFormat(cmd))
			}
			if err := resolveSafeInputFlags(cmd, spec.Params, vals); err != nil {
				return inputError(cmd, err)
			}
			changed := operationChangedFlags(cmd, spec.Params)
			if err := validateRequiredParams(spec.Params, false, changed); err != nil {
				return UsageError(cmd, err)
			}
			if err := validateOperationEnums(CommandSpec{Params: spec.Params}, OperationInput{
				Values:  vals,
				Changed: changed,
			}); err != nil {
				return UsageError(cmd, err)
			}
			result, data, err := executeWorkflow(cmd, spec, vals)
			if err != nil {
				return err
			}
			if data == nil {
				var marshalErr error
				data, marshalErr = json.Marshal(result)
				if marshalErr != nil {
					return NewOperationalError(StageRemoteSucceeded, "cannot encode the workflow result", "", marshalErr)
				}
			}
			if err := FormatCommandOutput(cmd, data, format, spec.Output); err != nil {
				return NewOperationalError(StageRemoteSucceeded, "cannot render the workflow result", "", err)
			}
			return nil
		},
	}
	configureParamFlagAliases(cmd, spec.Params)
	for _, p := range spec.Params {
		bindParamFlag(cmd, vals, p, false)
	}
	if spec.Deprecated {
		cmd.Deprecated = "this command is deprecated"
	}
	return cmd
}

func executeWorkflow(cmd *cobra.Command, spec WorkflowSpec, vals map[string]any) (WorkflowResult, []byte, error) {
	state := workflowState{
		inputs:  workflowInputValues(cmd, spec, vals),
		steps:   map[string]any{},
		skipped: map[string]bool{},
	}
	result := WorkflowResult{Status: "ok", Steps: make([]WorkflowStepResult, 0, len(spec.Steps))}
	var reporter hostReporter
	for _, step := range spec.Steps {
		stepResult := WorkflowStepResult{ID: step.ID, Status: "ok"}
		fail := func(err error) (WorkflowResult, []byte, error) {
			stepResult.Status = "failed"
			result.Status = "failed"
			result.Steps = append(result.Steps, stepResult)
			known := apiErrorWithKnownDetail(step.Operation, err)
			classified := ClassifyError(known)
			detail := classified.Detail
			if detail == "" {
				detail = classified.Message
			}
			op := NewOperationalError(StageWorkflowStep, detail, "inspect the failed step and completed steps before running the workflow again", known)
			op.Code, op.ExitCode, op.StepID = classified.Code, classified.ExitCode, step.ID
			return result, nil, &WorkflowError{StepID: step.ID, Err: op, Result: result}
		}
		skip := func() {
			state.skipped[step.ID] = true
			stepResult.Status = "skipped"
			result.Steps = append(result.Steps, stepResult)
		}
		run, err := evalWorkflowConditions(step.When, state)
		if err != nil {
			if errors.Is(err, errStepSkipped) {
				skip()
				continue
			}
			return fail(err)
		}
		if !run {
			skip()
			continue
		}

		input, err := workflowOperationInput(step, state)
		if err != nil {
			if errors.Is(err, errStepSkipped) {
				skip()
				continue
			}
			return fail(err)
		}
		if err := resolveCommandContexts(cmd, step.Operation, &input); err != nil {
			return fail(err)
		}
		if err := validateOperationInput(step.Operation, input); err != nil {
			return fail(UsageError(cmd, err))
		}

		host, clientOpts, err := operationHostOptions(cmd, step.Operation, false)
		if err != nil {
			return fail(err)
		}
		reporter.noticeImplicitHost(cmd.ErrOrStderr(), host)

		opResult, err := InvokeOperation(cmd.Context(), step.Operation, input, OperationOptions{
			Hostname:   host.Hostname,
			HostSource: host.Source,
			Client:     clientOpts,
		})
		if err != nil {
			return fail(err)
		}
		state.steps[step.ID] = workflowStepValue(opResult.Data)
		if opResult.Outcome == OperationOutcomePaused {
			stepResult.Status = OperationOutcomePaused
			result.Status = OperationOutcomePaused
			result.Steps = append(result.Steps, stepResult)
			return result, opResult.Data, nil
		}
		result.Steps = append(result.Steps, stepResult)
	}
	var value any
	switch {
	case len(spec.OutputSteps) > 0:
		value = state.selectedSteps(spec.OutputSteps)
	case strings.TrimSpace(spec.OutputFrom) != "":
		var err error
		value, err = evalWorkflowValue(spec.OutputFrom, state, workflowOutput)
		if errors.Is(err, errStepSkipped) {
			return result, nil, nil
		}
		if err != nil {
			return result, nil, NewOperationalError(StageRemoteSucceeded, "cannot resolve the workflow output", "", err)
		}
	default:
		return result, nil, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return result, nil, NewOperationalError(StageRemoteSucceeded, "cannot resolve the workflow output", "", err)
	}
	return result, data, nil
}
