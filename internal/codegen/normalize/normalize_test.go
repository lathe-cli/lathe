package normalize

import (
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestNormalize_CoreBehaviors(t *testing.T) {
	noID := Normalize(noOpID())[0]
	testutil.Check(t, noID.OperationID == "getUsers" && noID.Use == "get-users", "noOpID = %+v", noID)
	env := Normalize(sharedEndpointEnvelope())
	testutil.Check(t, len(env) == 2 && env[0].RequestBody.Template != "" && env[0].RequestBody.MergePath == "variables", "envelope = %+v", env)
	page := Normalize(paginationCursor())[0]
	testutil.Check(t, page.Output.Pagination != nil && page.Output.Pagination.Strategy == "cursor" && page.Output.ListPath == "items" && len(page.Output.DefaultColumns) == 2, "pagination = %+v", page.Output)
	sse := Normalize(streamingSSE())[0]
	testutil.Check(t, sse.Output.Streaming != nil && sse.Output.Streaming.Strategy == "sse", "streaming = %+v", sse.Output)
	pub := Normalize(securityPublic())[0]
	testutil.Check(t, pub.Security != nil && pub.Security.Public, "public = %+v", pub.Security)
	scoped := Normalize(securityScopes())[0]
	testutil.Check(t, scoped.Security != nil && !scoped.Security.Public && len(scoped.Security.Scopes) == 2, "scopes = %+v", scoped.Security)
}

func noOpID() *rawir.RawModule {
	return &rawir.RawModule{
		Name: "demo",
		Operations: []rawir.RawOperation{{
			Group:       "Users",
			OperationID: "",
			Method:      "GET",
			Path:        "/users",
			Responses:   map[string]*rawir.RawResponse{},
		}},
	}
}

func sharedEndpointEnvelope() *rawir.RawModule {
	return &rawir.RawModule{
		Name: "demo",
		Operations: []rawir.RawOperation{
			{
				Group:       "Apps",
				OperationID: "Apps_CreateApp",
				Summary:     "Create an app.",
				Method:      "POST",
				Path:        "/graphql",
				RequestBody: &rawir.RawRequestBody{
					Required:  true,
					MediaType: "application/json",
					Template:  `{"query":"mutation CreateApp{createApp{id}}","variables":{}}`,
					MergePath: "variables",
				},
				Responses: map[string]*rawir.RawResponse{},
			},
			{
				Group:       "Apps",
				OperationID: "Apps_ListApps",
				Summary:     "List apps.",
				Method:      "POST",
				Path:        "/graphql",
				RequestBody: &rawir.RawRequestBody{
					Required:  true,
					MediaType: "application/json",
					Template:  `{"query":"query ListApps{apps{id}}","variables":{}}`,
					MergePath: "variables",
				},
				Responses: map[string]*rawir.RawResponse{},
			},
		},
	}
}

func paginationCursor() *rawir.RawModule {
	return &rawir.RawModule{
		Name: "demo",
		Schemas: map[string]*rawir.RawSchema{
			"Item": {Type: "object", Properties: map[string]*rawir.RawSchema{
				"id":   {Type: "string"},
				"name": {Type: "string"},
			}},
		},
		Operations: []rawir.RawOperation{{
			Group:       "Items",
			OperationID: "Items_List",
			Summary:     "List items with pagination.",
			Method:      "GET",
			Path:        "/items",
			Parameters: []rawir.RawParameter{
				{Name: "page_token", In: "query", Type: "string", Description: "Pagination token."},
				{Name: "limit", In: "query", Type: "integer", Description: "Page size."},
			},
			Responses: map[string]*rawir.RawResponse{
				"200": {Schema: &rawir.RawSchema{
					Type: "object",
					Properties: map[string]*rawir.RawSchema{
						"items":           {Type: "array", Items: &rawir.RawSchema{Ref: rawir.RefPrefix + "Item"}},
						"next_page_token": {Type: "string"},
					},
				}},
			},
		}},
	}
}

func streamingSSE() *rawir.RawModule {
	return &rawir.RawModule{
		Name: "demo",
		Operations: []rawir.RawOperation{{
			Group:       "Events",
			OperationID: "Events_Watch",
			Summary:     "Watch events.",
			Method:      "GET",
			Path:        "/events",
			Produces:    []string{"text/event-stream"},
			Responses: map[string]*rawir.RawResponse{
				"200": {MediaType: "text/event-stream"},
			},
		}},
	}
}

func securityPublic() *rawir.RawModule {
	return &rawir.RawModule{
		Name: "demo",
		Operations: []rawir.RawOperation{{
			Group:       "Health",
			OperationID: "Health_Check",
			Summary:     "Health check.",
			Method:      "GET",
			Path:        "/healthz",
			Responses:   map[string]*rawir.RawResponse{},
			Security:    []rawir.RawSecurityReq{},
		}},
	}
}

func securityScopes() *rawir.RawModule {
	return &rawir.RawModule{
		Name: "demo",
		Operations: []rawir.RawOperation{{
			Group:       "Pets",
			OperationID: "Pets_Delete",
			Summary:     "Delete a pet.",
			Method:      "DELETE",
			Path:        "/pets/{id}",
			Parameters: []rawir.RawParameter{
				{Name: "id", In: "path", Required: true, Type: "string"},
			},
			Responses: map[string]*rawir.RawResponse{},
			Security: []rawir.RawSecurityReq{{
				Schemes: []rawir.RawSecurityScheme{{
					Name:   "petstore_auth",
					Type:   "oauth2",
					Scopes: []string{"write:pets", "read:pets"},
				}},
			}},
		}},
	}
}
