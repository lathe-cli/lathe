package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const DefaultMaxPages = 100
const PaginationStrategyPage = "page"

func PaginateAll(ctx context.Context, hostname, method, basePath string, body any, opts ClientOptions, hint PaginationHint, listPath string, maxPages int) ([]byte, error) {
	return paginateAll(ctx, hostname, method, basePath, body, opts, hint, listPath, "", maxPages)
}

func paginateAll(ctx context.Context, hostname, method, basePath string, body any, opts ClientOptions, hint PaginationHint, listPath, errorPath string, maxPages int) ([]byte, error) {
	if maxPages <= 0 {
		maxPages = DefaultMaxPages
	}

	var allItems []json.RawMessage
	currentPath := basePath
	var previousToken string
	var position int
	if hint.Strategy == "offset" || hint.Strategy == PaginationStrategyPage {
		_, query, _ := strings.Cut(basePath, "?")
		values, _ := url.ParseQuery(query)
		position, _ = strconv.Atoi(values.Get(hint.TokenParam))
		if hint.Strategy == PaginationStrategyPage && !values.Has(hint.TokenParam) {
			position = 1
		}
	}

	for page := 0; page < maxPages; page++ {
		res, err := DoRawFull(ctx, hostname, method, currentPath, body, opts)
		if err != nil {
			return nil, err
		}
		data := res.Body
		if errorPath != "" {
			if err := checkResponseErrorPath(data, errorPath, res.redactCredential); err != nil {
				return nil, err
			}
		}

		items, err := extractItemsStrict(data, listPath)
		if err != nil {
			return nil, paginationError(err)
		}
		token, err := paginationToken(data, hint.TokenField)
		if err != nil {
			return nil, paginationError(err)
		}
		if (hint.Strategy == "cursor" || hint.Strategy == "body-cursor") && token != "" && token == previousToken {
			return nil, paginationError(fmt.Errorf("pagination cursor did not advance"))
		}
		previousToken = token
		allItems = append(allItems, items...)

		switch hint.Strategy {
		case "cursor":
			if token == "" {
				goto done
			}
			currentPath = setQueryParam(basePath, hint.TokenParam, token)
		case "body-cursor":
			if hasNext, ok := extractJSONBool(data, relayHasNextPath(hint.TokenField)); ok && !hasNext {
				goto done
			}
			if token == "" {
				goto done
			}
			nextBody, berr := setBodyParam(body, hint.TokenParam, token)
			if berr != nil {
				return nil, berr
			}
			body = nextBody
		case "offset", PaginationStrategyPage:
			if len(items) == 0 {
				goto done
			}
			if hint.Strategy == PaginationStrategyPage {
				position++
			} else {
				position += len(items)
			}
			currentPath = setQueryParam(basePath, hint.TokenParam, strconv.Itoa(position))
		default:
			goto done
		}
	}
done:
	return buildMergedJSON(allItems, listPath)
}

func setBodyParam(body any, path string, value string) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("pagination token body path is empty")
	}

	var raw []byte
	switch v := body.(type) {
	case []byte:
		raw = v
	case json.RawMessage:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode pagination body: %w", err)
		}
	}
	decoded, err := decodeNumberPreserving(raw)
	if err != nil {
		return nil, fmt.Errorf("pagination body is not JSON: %w", err)
	}
	root, ok := decoded.(map[string]any)
	if !ok || root == nil {
		return nil, fmt.Errorf("pagination body must be a JSON object")
	}
	if err := setNestedPath(root, path, value); err != nil {
		return nil, err
	}
	return json.Marshal(root)
}

func paginationError(cause error) *LatheError {
	err := newAPIError(cause, 0)
	err.Detail = sanitizeErrorDetail(cause.Error())
	err.Hint = "inspect the pagination fields and the API response before continuing"
	return err
}

func paginationToken(data []byte, field string) (string, error) {
	if field == "" {
		return "", nil
	}
	root, err := decodeNumberPreserving(data)
	if err != nil {
		return "", fmt.Errorf("pagination response is not valid JSON")
	}
	value, present := getNestedPath(root, field)
	if !present || value == nil {
		return "", nil
	}
	token, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("pagination cursor must be a string or null")
	}
	return token, nil
}

func extractItemsStrict(data []byte, listPath string) ([]json.RawMessage, error) {
	root, err := decodeNumberPreserving(data)
	if err != nil {
		return nil, fmt.Errorf("pagination response is not valid JSON")
	}
	value := root
	if listPath != "" {
		var ok bool
		value, ok = getNestedPath(root, listPath)
		if !ok {
			return nil, fmt.Errorf("pagination list is missing from the API response")
		}
	}
	arr, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("pagination list must be a JSON array")
	}
	out := make([]json.RawMessage, 0, len(arr))
	for _, v := range arr {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

func extractJSONString(data []byte, field string) string {
	if field == "" {
		return ""
	}
	obj, err := decodeNumberPreserving(data)
	if err != nil {
		return ""
	}
	raw, ok := getNestedPath(obj, field)
	if !ok {
		return ""
	}
	s, _ := raw.(string)
	return s
}

func extractJSONBool(data []byte, field string) (bool, bool) {
	if field == "" {
		return false, false
	}
	obj, err := decodeNumberPreserving(data)
	if err != nil {
		return false, false
	}
	raw, ok := getNestedPath(obj, field)
	if !ok {
		return false, false
	}
	b, ok := raw.(bool)
	return b, ok
}

func relayHasNextPath(tokenField string) string {
	if tokenField == "endCursor" {
		return "hasNextPage"
	}
	return strings.TrimSuffix(tokenField, ".endCursor") + ".hasNextPage"
}

func setQueryParam(basePath, key, value string) string {
	pathPart, queryStr, _ := strings.Cut(basePath, "?")
	var b strings.Builder
	if queryStr != "" {
		for _, pair := range strings.Split(queryStr, "&") {
			name, _, _ := strings.Cut(pair, "=")
			decoded, err := url.QueryUnescape(name)
			if err != nil {
				decoded = name
			}
			if decoded == key {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(pair)
		}
	}
	if b.Len() > 0 {
		b.WriteByte('&')
	}
	b.WriteString(url.QueryEscape(key))
	b.WriteByte('=')
	b.WriteString(url.QueryEscape(value))
	return pathPart + "?" + b.String()
}

func buildMergedJSON(items []json.RawMessage, listPath string) ([]byte, error) {
	if items == nil {
		items = []json.RawMessage{}
	}
	if listPath == "" {
		return json.Marshal(items)
	}
	envelope := map[string]any{}
	if err := setNestedPath(envelope, listPath, items); err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}
