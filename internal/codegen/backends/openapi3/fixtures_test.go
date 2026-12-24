package openapi3

const openapi31NullableTypeArrayJSON = `{
  "openapi": "3.1.0",
  "paths": {
    "/threads": {
      "get": {
        "operationId": "Thread_List",
        "tags": ["Threads"],
        "parameters": [
          {"name": "archived", "in": "query", "schema": {"type": ["boolean", "null"]}}
        ],
        "responses": {
          "200": {
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "name": {"type": ["string", "null"]}
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}`

const openapi31MultiTypeUnionJSON = `{
  "openapi": "3.1.0",
  "paths": {
    "/threads": {
      "get": {
        "operationId": "Thread_List",
        "tags": ["Threads"],
        "parameters": [
          {"name": "filter", "in": "query", "schema": {"type": ["string", "integer"]}}
        ],
        "responses": {}
      }
    }
  }
}`
