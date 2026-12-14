package openapi3

func materializeParameterSchemas(doc *oas3Doc) {
	if doc.Components == nil {
		return
	}
	resolve := func(params []parameter) {
		for i := range params {
			schema := params[i].Schema
			seen := map[string]bool{}
			for schema != nil && schema.Ref != "" {
				name, err := referenceName(schema.Ref, "schemas")
				if err != nil || seen[name] || doc.Components.Schemas[name] == nil {
					break
				}
				seen[name] = true
				base := *doc.Components.Schemas[name]
				if schema.Type.Value != "" {
					base.Type = schema.Type
				}
				if schema.Format != "" {
					base.Format = schema.Format
				}
				if schema.Default != nil {
					base.Default = schema.Default
				}
				if schema.Enum != nil {
					base.Enum = schema.Enum
				}
				schema = &base
			}
			params[i].Schema = schema
		}
	}
	for _, item := range doc.Paths {
		resolve(item.Parameters)
		for _, pair := range item.operations() {
			if pair.op != nil {
				resolve(pair.op.Parameters)
			}
		}
	}
}
