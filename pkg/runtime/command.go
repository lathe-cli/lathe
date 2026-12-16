package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func buildCmd(s CommandSpec, parent *cobra.Command) *cobra.Command {
	vals := make(map[string]any, len(s.Params))
	var bodyFile string
	var bodySets []string
	var bodyStringSets []string
	controls := WiredControls{}
	var paginateAll bool
	var maxPages int
	var waitPoll bool
	var dryRun bool
	var liveStream bool
	var outputFile string

	positionals := positionalParams(s.Params)
	cmd := &cobra.Command{
		Use:     s.Use,
		Aliases: s.Aliases,
		Short:   s.Short,
		Long:    s.Long,
		Example: s.Example,
		Args:    UsageArgs(cobra.NoArgs),
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			if err := cmd.ValidateRequiredFlags(); err != nil {
				return UsageError(cmd, WithUsageDetail(err, requiredFlagsDetail(cmd)))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			format, _ := cmd.Root().PersistentFlags().GetString("output")
			if _, ok := lookupFormatter(format); !ok {
				return UsageError(cmd, InvalidOutputFormat(cmd))
			}
			if liveStream && format != "table" {
				return NewUsageFault(cmd, "live stream output requires --output table", "")
			}
			if liveStream && waitPoll {
				return NewUsageFault(cmd, "live stream output cannot be combined with wait polling", "")
			}
			changed := operationChangedFlags(cmd, s.Params)
			if err := bindPositionalArgs(cmd, args, positionals, changed); err != nil {
				return UsageError(cmd, err)
			}
			if err := resolveSafeInputFlags(cmd, s.Params, vals); err != nil {
				return inputError(cmd, err)
			}
			input := OperationInput{Values: vals, Changed: changed}
			if err := resolveCommandContexts(cmd, s, &input); err != nil {
				return err
			}
			if err := validateRequiredParams(s.Params, s.RequestBody != nil, input.Changed); err != nil {
				return UsageError(cmd, err)
			}

			hasFile := controls.Body != nil && cmd.Flags().Changed(controls.Body.File)
			var fileBody []byte
			var err error
			if hasFile {
				fileBody, err = ReadBodyContext(cmd.Context(), bodyFile)
				if err != nil {
					return inputError(cmd, err)
				}
			}
			input.FileBody = fileBody
			input.HasFile = hasFile
			input.BodySets = bodySets
			input.BodyStringSets = bodyStringSets
			if err := validateOperationInput(s, input); err != nil {
				bodyFlags := CatalogBodyFlags{}
				if controls.Body != nil {
					bodyFlags = *controls.Body
				}
				return bodyUsageError(cmd, err, bodyFlags.File, bodyFlags.Set, bodyFlags.SetStr)
			}

			if s.Output.Binary && !dryRun && outputFile == "" {
				return binaryOutputUsage(cmd, controls.OutputFile, nil)
			}

			host, clientOpts, err := operationHostOptions(cmd, s, dryRun)
			if err != nil {
				return err
			}
			if !dryRun {
				var reporter hostReporter
				reporter.noticeImplicitHost(cmd.ErrOrStderr(), host)
			}

			output := operationOutput{}
			var sink *binaryFile
			if s.Output.Binary && !dryRun {
				if outputFile == "-" {
					output.raw = cmd.OutOrStdout()
				} else {
					sink, err = createBinaryFile(outputFile)
					if err != nil {
						return binaryOutputUsage(cmd, controls.OutputFile, err)
					}
					defer sink.abort()
					output.raw = sink.tmp
				}
			} else if s.Output.Streaming != nil && format == "raw" && !waitPoll {
				output.raw = cmd.OutOrStdout()
			} else if liveStream && format == "table" {
				output.live = cmd.OutOrStdout()
			}
			result, err := invokeOperation(cmd.Context(), s, input, OperationOptions{
				Hostname:    host.Hostname,
				HostSource:  host.Source,
				Client:      clientOpts,
				DryRun:      dryRun,
				PaginateAll: paginateAll,
				MaxPages:    maxPages,
				Wait:        waitPoll,
			}, output)
			if sink != nil && err == nil {
				if cerr := sink.commit(); cerr != nil {
					return binaryCommitError(cerr)
				}
			}
			if err != nil {
				return apiErrorWithKnownDetail(s, err)
			}
			if result.DryRun != nil {
				return writeDryRun(*result.DryRun, cmd.OutOrStdout())
			}
			if output.raw != nil || output.live != nil {
				return nil
			}
			if err := FormatCommandOutput(cmd, result.Data, format, s.Output); err != nil {
				return NewOperationalError(StageRemoteSucceeded, "cannot render the response", "", err)
			}
			return nil
		},
	}
	if len(positionals) > 0 {
		for _, p := range positionals {
			cmd.Use += " [" + p.Argument + "]"
		}
		cmd.Args = UsageArgs(cobra.MaximumNArgs(len(positionals)))
	}
	configureParamFlagAliases(cmd, s.Params)

	for i := range s.Params {
		bindParamFlag(cmd, vals, s.Params[i], s.RequestBody != nil)
	}
	if s.RequestBody != nil && !hasFormDataParams(s.Params) && !isMultipartMediaType(s.RequestBody.MediaType) {
		controls.Body = &CatalogBodyFlags{}
		controls.Body.File = controlFlagName(cmd, "file", parent)
		controls.Body.Set = controlFlagName(cmd, "set", parent)
		controls.Body.SetStr = controlFlagName(cmd, "set-str", parent)
		fileHelp := "path to JSON body file, or '-' for stdin"
		setHelp := fmt.Sprintf("set body field, e.g. --%s spec.replicas=3; infer booleans, null, numbers, and []; use dotted paths, key[0]=value, or --%s for objects and non-empty arrays (repeatable)", controls.Body.Set, controls.Body.File)
		setStrHelp := fmt.Sprintf("set body field as string, e.g. --%s spec.replicas=3 (repeatable; nested via dots)", controls.Body.SetStr)
		if s.RequestBody.Required && !s.RequestBody.EmptyObject && s.RequestBody.Template == "" {
			suffix := fmt.Sprintf(" (use --%s, --%s, or --%s)", controls.Body.File, controls.Body.Set, controls.Body.SetStr)
			fileHelp += suffix
			setHelp += suffix
			setStrHelp += suffix
		}
		if len(s.RequestBody.SetOnlyFields) > 0 {
			suffix := fmt.Sprintf(" (no typed flags for body fields: %s)", strings.Join(s.RequestBody.SetOnlyFields, ", "))
			setHelp += suffix
			setStrHelp += suffix
		}
		shorthand := "f"
		if cmd.Flags().ShorthandLookup(shorthand) != nil || parent.PersistentFlags().ShorthandLookup(shorthand) != nil || parent.InheritedFlags().ShorthandLookup(shorthand) != nil {
			shorthand = ""
		}
		cmd.Flags().StringVarP(&bodyFile, controls.Body.File, shorthand, "", fileHelp)
		cmd.Flags().StringArrayVar(&bodySets, controls.Body.Set, nil, setHelp)
		cmd.Flags().StringArrayVar(&bodyStringSets, controls.Body.SetStr, nil, setStrHelp)
		attachBodyHelp(cmd, parent, s, *controls.Body)
	}
	if s.Output.Binary {
		controls.OutputFile = controlFlagName(cmd, "output-file", parent)
		cmd.Flags().StringVar(&outputFile, controls.OutputFile, "", "write the binary response to a new file, or '-' for stdout")
	}
	if s.Output.Pagination != nil {
		controls.All = controlFlagName(cmd, "all", parent)
		controls.MaxPages = controlFlagName(cmd, "max-pages", parent)
		cmd.Flags().BoolVar(&paginateAll, controls.All, false, "fetch all pages")
		cmd.Flags().IntVar(&maxPages, controls.MaxPages, DefaultMaxPages, "maximum pages to fetch with --"+controls.All)
	}
	if !s.Output.Binary && catalogMutation(s) != MutationRead && (s.Method == "POST" || s.Method == "PUT" || s.Method == "DELETE" || s.Method == "PATCH") {
		controls.Wait = controlFlagName(cmd, "wait", parent)
		cmd.Flags().BoolVar(&waitPoll, controls.Wait, false, "poll until long-running operation completes")
	}
	if s.Output.Streaming != nil && s.Output.Streaming.Policy != nil && s.Output.Streaming.Policy.Live != nil {
		controls.Stream = controlFlagName(cmd, "stream", parent)
		cmd.Flags().BoolVar(&liveStream, controls.Stream, false, "print configured stream fields as they arrive (requires -o table)")
	}
	controls.DryRun = controlFlagName(cmd, "dry-run", parent)
	cmd.Flags().BoolVar(&dryRun, controls.DryRun, false, "print resolved request JSON without sending it")
	attachWiredControls(cmd, controls)
	cmd.Hidden = s.Hidden
	if s.Deprecated {
		cmd.Deprecated = "this command is deprecated"
	}
	if s.Security != nil && len(s.Security.Scopes) > 0 {
		description := cmd.Long
		if description == "" {
			description = cmd.Short
		}
		cmd.Long = fmt.Sprintf("%s\n\nRequired scopes: %s", description, strings.Join(s.Security.Scopes, ", "))
	}
	return cmd
}

func binaryOutputUsage(cmd *cobra.Command, flag string, cause error) error {
	detail := fmt.Sprintf("binary response requires --%s <new-file> or --%s -", flag, flag)
	switch {
	case cause == nil:
		cause = errors.New(detail)
	case errors.Is(cause, errBinaryOutputExists):
		detail = fmt.Sprintf("--%s refuses an existing path; choose a new file", flag)
	default:
		detail = fmt.Sprintf("cannot write binary response with --%s", flag)
		if errno := pathFreeErrno(cause); errno != "" {
			detail += ": " + errno
		}
	}
	return UsageError(cmd, WithUsageDetail(cause, detail))
}

func binaryCommitError(cause error) error {
	return NewOperationalError(StageRemoteSucceeded, "the request completed and the file was not written", "", cause)
}

func inputError(cmd *cobra.Command, err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	return UsageError(cmd, err)
}

func apiErrorWithKnownDetail(s CommandSpec, err error) error {
	var he *HTTPError
	if !errors.As(err, &he) {
		return err
	}
	le := ClassifyError(err)
	if le.Detail == "" {
		for _, ke := range s.KnownErrors {
			if ke.Status == he.Status && ke.Cause != "" {
				le.Detail = sanitizeErrorDetail(ke.Cause)
				break
			}
		}
	}
	return le
}

func requiredFlagsDetail(cmd *cobra.Command) string {
	missing := make([]string, 0)
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Changed {
			return
		}
		if slices.Contains(f.Annotations[cobra.BashCompOneRequiredFlag], "true") {
			missing = append(missing, "--"+f.Name)
		}
	})
	if len(missing) == 0 {
		return ""
	}
	return "missing required: " + strings.Join(missing, ", ")
}

func controlFlagName(cmd *cobra.Command, name string, parent *cobra.Command) string {
	exists := func(name string) bool {
		return commandFlagExists(cmd, name) || persistentFlagExists(parent, name)
	}
	if !exists(name) {
		return name
	}
	base := "lathe-" + name
	if !exists(base) {
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !exists(candidate) {
			return candidate
		}
	}
}

const wiredControlsAnnotation = "lathe.controls.wired"
const controlRoleAnnotation = "lathe.control.role"

type WiredControls struct {
	Body       *CatalogBodyFlags `json:"body,omitempty"`
	DryRun     string            `json:"dry_run,omitempty"`
	OutputFile string            `json:"output_file,omitempty"`
	All        string            `json:"all,omitempty"`
	MaxPages   string            `json:"max_pages,omitempty"`
	Wait       string            `json:"wait,omitempty"`
	Stream     string            `json:"stream,omitempty"`
}

func (w WiredControls) roles() map[string]string {
	roles := map[string]string{"dry_run": w.DryRun, "output_file": w.OutputFile, "all": w.All, "max_pages": w.MaxPages, "wait": w.Wait, "stream": w.Stream}
	if w.Body != nil {
		roles["body.file"] = w.Body.File
		roles["body.set"] = w.Body.Set
		roles["body.set_str"] = w.Body.SetStr
	}
	return roles
}

func attachWiredControls(cmd *cobra.Command, controls WiredControls) {
	for role, name := range controls.roles() {
		if name == "" {
			continue
		}
		flag := cmd.Flags().Lookup(name)
		if flag.Annotations == nil {
			flag.Annotations = map[string][]string{}
		}
		flag.Annotations[controlRoleAnnotation] = []string{role}
	}
	raw, err := json.Marshal(controls)
	if err != nil {
		panic(err)
	}
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[wiredControlsAnnotation] = string(raw)
}

func CommandControls(cmd *cobra.Command) WiredControls {
	var controls WiredControls
	if cmd != nil {
		_ = json.Unmarshal([]byte(cmd.Annotations[wiredControlsAnnotation]), &controls)
	}
	return controls
}

func ValidateWiredControls(cmd *cobra.Command) error {
	controls := CommandControls(cmd)
	types := map[string]string{"body.file": "string", "body.set": "stringArray", "body.set_str": "stringArray", "dry_run": "bool", "output_file": "string", "all": "bool", "max_pages": "int", "wait": "bool", "stream": "bool"}
	for role, name := range controls.roles() {
		if name == "" {
			if strings.HasPrefix(role, "body.") {
				return fmt.Errorf("missing wired %s control", role)
			}
			continue
		}
		flag := cmd.Flags().Lookup(name)
		if flag == nil || flag.Value.Type() != types[role] || !slices.Equal(flag.Annotations[controlRoleAnnotation], []string{role}) {
			return fmt.Errorf("--%s is not wired to the %s control", name, role)
		}
	}
	return nil
}
