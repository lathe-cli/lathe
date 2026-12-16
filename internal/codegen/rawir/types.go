package rawir

type RawModule struct {
	GroupDescriptions map[string]string `json:",omitempty"`

	Name       string
	Operations []RawOperation
	Schemas    map[string]*RawSchema
}

type RawOperation struct {
	GroupPath      []string `json:",omitempty"`
	Group          string
	OperationID    string
	Summary        string
	Description    string
	Method         string
	Path           string
	ServerBasePath string `json:",omitempty"`
	Parameters     []RawParameter
	RequestBody    *RawRequestBody
	Responses      map[string]*RawResponse
	Produces       []string
	Security       []RawSecurityReq
	Output         *RawOutputHints `json:",omitempty"`
}

type RawSecurityReq struct {
	Schemes []RawSecurityScheme
}

type RawSecurityScheme struct {
	Name   string
	Type   string
	Scheme string
	In     string
	Param  string
	Scopes []string
}

type RawParameter struct {
	PathPattern   string `json:",omitempty"`
	Name          string
	In            string
	Required      bool
	Type          string
	Description   string
	Default       string
	Enum          []string
	ItemEnum      []string `json:",omitempty"`
	Format        string
	Deprecated    bool
	Style         string `json:",omitempty"`
	Explode       *bool  `json:",omitempty"`
	AllowReserved bool   `json:",omitempty"`
}

type RawRequestBody struct {
	Required  bool
	MediaType string     `json:",omitempty"`
	Schema    *RawSchema `json:",omitempty"`

	PartContentTypes map[string]string `json:",omitempty"`

	Template      string   `json:",omitempty"`
	MergePath     string   `json:",omitempty"`
	SetOnlyFields []string `json:",omitempty"`
}

type RawResponse struct {
	Schema    *RawSchema
	MediaType string
}

type RawOutputHints struct {
	ListPath          string   `json:",omitempty"`
	ResultPath        string   `json:",omitempty"`
	ErrorPath         string   `json:",omitempty"`
	DefaultColumns    []string `json:",omitempty"`
	ResponseMediaType string   `json:",omitempty"`
	Pagination        *RawPaginationHint
}

type RawPaginationHint struct {
	Strategy   string
	TokenParam string
	TokenField string
	LimitParam string
}

type RawSchema struct {
	Ref                  string
	Type                 string
	Description          string   `json:",omitempty"`
	Format               string   `json:",omitempty"`
	Nullable             bool     `json:",omitempty"`
	ReadOnly             bool     `json:",omitempty"`
	Enum                 []string `json:",omitempty"`
	Properties           map[string]*RawSchema
	PatternProperties    map[string]*RawSchema `json:",omitempty"`
	Not                  *RawSchema            `json:",omitempty"`
	Required             []string              `json:",omitempty"`
	Items                *RawSchema
	AnyOf                []*RawSchema             `json:",omitempty"`
	OneOf                []*RawSchema             `json:",omitempty"`
	AllOf                []*RawSchema             `json:",omitempty"`
	ResponseAllOf        []*RawSchema             `json:",omitempty"`
	AdditionalProperties *RawAdditionalProperties `json:",omitempty"`
}

type RawAdditionalProperties struct {
	Allowed bool
	Schema  *RawSchema
}

const RefPrefix = "#/definitions/"

func Resolve(s *RawSchema, defs map[string]*RawSchema) *RawSchema {
	if s == nil {
		return nil
	}
	if s.Ref == "" {
		return s
	}
	if len(s.Ref) < len(RefPrefix) || s.Ref[:len(RefPrefix)] != RefPrefix {
		return nil
	}
	return defs[s.Ref[len(RefPrefix):]]
}
