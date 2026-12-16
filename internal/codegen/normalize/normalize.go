package normalize

import (
	"cmp"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func Normalize(mod *rawir.RawModule) []runtime.CommandSpec {
	specs, _ := NormalizeWithWarnings(mod)
	return specs
}

func NormalizeWithWarnings(mod *rawir.RawModule) ([]runtime.CommandSpec, []FlagRename) {
	trim := commonNoisePrefix(mod.Operations)
	bodyGraph := newSchemaGraphBuilder(mod.Schemas, true)
	var specs []runtime.CommandSpec
	var warnings []FlagRename
	for _, op := range mod.Operations {

		opID := op.OperationID
		useName := ""
		if opID == "" {
			opID = synthOperationID(op.Method, op.Path)
			useName = synthUseName(op.Method, op.Path, trim)
		} else {
			useName = kebabFromID(opNameFromID(opID, group(op), mod.Name))
		}
		if opID == "" || useName == "" {
			continue
		}
		spec := runtime.CommandSpec{
			Group:       group(op),
			GroupShort:  mod.GroupDescriptions[group(op)],
			Use:         useName,
			Short:       pickShort(op),
			OperationID: opID,
			Method:      op.Method,
			PathTpl:     joinBasePath(op.ServerBasePath, op.Path),
		}
		legacyGroup := strings.Fields(strings.ToLower(spec.Group))
		if len(legacyGroup) > 0 && (strings.Contains(spec.Group, "/") || runtime.ValidateGroupPath(legacyGroup[0]) != nil) {
			spec.GroupPath = legacyGroup[:1]
		}

		if len(op.GroupPath) > 0 {
			spec.GroupPath = append([]string(nil), op.GroupPath...)
		}

		for _, pp := range op.Parameters {
			switch pp.In {
			case runtime.InPath, runtime.InQuery, runtime.InHeader, runtime.InCookie, runtime.InFormData, runtime.InVariable:
				spec.Params = append(spec.Params, parameter(pp))
			}
		}
		disambiguatePathParamFlags(spec.Params)
		disambiguateCookieParamFlags(spec.Params)
		if op.RequestBody != nil {
			schema := bodyGraph.compile(op.RequestBody.Schema)
			spec.RequestBody = &runtime.RequestBody{
				Required:      op.RequestBody.Required,
				MediaType:     op.RequestBody.MediaType,
				Schema:        schema,
				Template:      op.RequestBody.Template,
				MergePath:     op.RequestBody.MergePath,
				SetOnlyFields: append([]string(nil), op.RequestBody.SetOnlyFields...),
			}
			if schemaUsesDefs(schema) {
				spec.RequestBody.Defs = bodyGraph.defs
			}
			bodyParams, unsupported := multipartBodyParams(op.RequestBody, mod.Schemas)
			disambiguateMultipartParamFlags(spec.Params, bodyParams)
			spec.Params = append(spec.Params, bodyParams...)
			if len(unsupported) > 0 {
				spec.RequestBody.UnsupportedFields = unsupported
			}
		}
		normalizeParamFlags(spec.Params)
		response := compatibleResponseSchema(op, mod.Schemas)
		spec.Output.Pagination = derivePagination(op, response)
		lp, itemRef := deriveList(response, mod.Schemas, spec.Output.Pagination != nil)
		spec.Output.ListPath = lp
		if itemRef != "" {
			spec.Output.DefaultColumns = defaultColumns(itemRef, mod.Schemas)
		}
		spec.Output.ResponseMediaType = deriveResponseMediaType(op)
		spec.Output.Binary = binaryResponse(op, spec.Output.ResponseMediaType, mod.Schemas)
		spec.Output.Streaming = deriveStreaming(op)
		applyRawOutputHints(&spec, op.Output)
		spec.Security = deriveSecurity(op)
		warnings = append(warnings, resolveReservedParamFlags(&spec)...)
		specs = append(specs, spec)
	}
	slices.SortFunc(specs, func(a, b runtime.CommandSpec) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Use, b.Use), cmp.Compare(a.OperationID, b.OperationID), cmp.Compare(a.PathTpl, b.PathTpl), cmp.Compare(a.Method, b.Method))
	})
	return specs, warnings
}
