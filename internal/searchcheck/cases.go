package searchcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Case struct {
	Query           string
	ExpectedCommand string
	MaxRank         int
}

type fields[T any] map[string]T

func (f *fields[T]) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("expected a JSON object")
	}
	*f = make(fields[T])
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok {
			return errors.New("expected a field name")
		}
		if _, exists := (*f)[name]; exists {
			return errors.New("duplicate field in search cases")
		}
		var value T
		if err := dec.Decode(&value); err != nil {
			return err
		}
		(*f)[name] = value
	}
	return nil
}

func Load(path string) ([]Case, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read search cases: %w", err)
	}
	var suite fields[[]fields[any]]
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		if err := decoder.Decode(&suite); err != nil {
			return nil, errors.New("invalid YAML search cases: use a cases list with unique field names")
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, errors.New("expected one search case document")
		}
	case ".json":
		if err := json.Unmarshal(data, &suite); err != nil {
			return nil, errors.New("invalid JSON search cases: use a cases list with unique field names")
		}
	default:
		return nil, errors.New("use a .yaml, .yml or .json file for search cases")
	}
	rows := suite["cases"]
	if len(suite) != 1 || len(rows) == 0 {
		return nil, errors.New("expected a single nonempty cases list")
	}
	cases := make([]Case, len(rows))
	for i, row := range rows {
		query, _ := row["query"].(string)
		want, _ := row["expected_command"].(string)
		rank, _ := row["max_rank"].(int)
		if number, ok := row["max_rank"].(json.Number); ok {
			rank, err = strconv.Atoi(number.String())
			if err != nil {
				return nil, fmt.Errorf("case %d needs a positive integer max_rank", i+1)
			}
		}
		switch {
		case strings.TrimSpace(query) == "":
			return nil, fmt.Errorf("case %d needs a nonempty query string", i+1)
		case strings.TrimSpace(want) == "":
			return nil, fmt.Errorf("case %d needs an expected_command path", i+1)
		case rank < 1:
			return nil, fmt.Errorf("case %d needs a positive integer max_rank", i+1)
		case len(row) != 3:
			return nil, fmt.Errorf("case %d accepts only query, expected_command and max_rank", i+1)
		}
		cases[i] = Case{Query: query, ExpectedCommand: want, MaxRank: rank}
	}
	return cases, nil
}
