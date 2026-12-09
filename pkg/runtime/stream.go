package runtime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

var errStreamTerminal = errors.New("stream terminal event")

func collectStream(r io.Reader, hint *StreamingHint, live io.Writer, outcome *string) ([]byte, error) {
	policy := hint.Policy
	if policy.DataFormat != "json" {
		return nil, newAPIError(fmt.Errorf("unsupported stream data format %q", policy.DataFormat), 0)
	}
	collected := map[string]any{}
	stopped := false
	handle := func(transportEvent string, data []byte) error {
		payload, err := decodeNumberPreserving(data)
		if err != nil {
			return newAPIError(fmt.Errorf("decode %s stream event: %w", hint.Strategy, err), 0)
		}
		event := transportEvent
		if event == "" && policy.EventNamePath != "" {
			if value, ok := getNestedPath(payload, policy.EventNamePath); ok {
				event, _ = value.(string)
			}
		}
		for _, field := range policy.Collect.Fields {
			if !slices.Contains(field.Events, event) {
				continue
			}
			value, ok := streamFieldValue(payload, field)
			if ok {
				if err := reduceStreamField(collected, field, value); err != nil {
					return newAPIError(err, 0)
				}
			}
		}
		if live != nil && policy.Live != nil && slices.Contains(policy.Live.Events, event) {
			if value, ok := streamValue(payload, policy.Live.From); ok {
				if err := writeStreamValue(live, value); err != nil {
					return fmt.Errorf("write live stream: %w", err)
				}
			}
		}
		if slices.Contains(policy.Collect.ErrorEvents, event) {
			return streamEventError(event, payload)
		}
		if slices.Contains(policy.Collect.PauseEvents, event) {
			*outcome = OperationOutcomePaused
			stopped = true
			return errStreamTerminal
		}
		if slices.Contains(policy.Collect.StopEvents, event) {
			stopped = true
			return errStreamTerminal
		}
		return nil
	}

	var err error
	switch hint.Strategy {
	case "sse":
		err = readSSE(r, handle)
	case "ndjson":
		err = readNDJSON(r, handle)
	default:
		err = newAPIError(fmt.Errorf("unsupported stream strategy %q", hint.Strategy), 0)
	}
	if err != nil && !errors.Is(err, errStreamTerminal) {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		var apiErr *LatheError
		if errors.As(err, &apiErr) {
			return nil, err
		}
		return nil, newAPIError(err, 0)
	}
	if policy.Collect.RequireStop && !stopped {
		return nil, newAPIError(fmt.Errorf("%s stream ended without a terminal event", hint.Strategy), 0)
	}
	return json.Marshal(collected)
}

const maxSSELineBytes = 1 << 20
const maxSSEEventBytes = 4 << 20

func readSSE(r io.Reader, handle func(string, []byte) error) error {
	reader := bufio.NewReader(r)
	skipLF := false
	readLine := func() (string, error) {
		var line []byte
		for {
			b, err := reader.ReadByte()
			if err != nil {
				return string(line), err
			}
			if skipLF {
				skipLF = false
				if b == '\n' {
					continue
				}
			}
			switch b {
			case '\r':
				skipLF = true
				return string(line), nil
			case '\n':
				return string(line), nil
			default:
				if len(line) >= maxSSELineBytes {
					return "", fmt.Errorf("sse line exceeds %d bytes", maxSSELineBytes)
				}
				line = append(line, b)
			}
		}
	}
	eventBytes := 0
	var event string
	var data [][]byte
	dispatch := func() error {
		eventBytes = 0
		if len(data) == 0 {
			event = ""
			return nil
		}
		err := handle(event, bytes.Join(data, []byte{'\n'}))
		event = ""
		data = data[:0]
		return err
	}
	firstLine := true
	for {
		line, err := readLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("read sse stream: %w", err)
		}
		eventBytes += len(line) + 1
		if eventBytes > maxSSEEventBytes {
			return fmt.Errorf("sse event exceeds %d bytes", maxSSEEventBytes)
		}
		if firstLine {
			line = strings.TrimPrefix(line, "\ufeff")
			firstLine = false
		}
		if line == "" {
			if dispatchErr := dispatch(); dispatchErr != nil {
				return dispatchErr
			}
		} else if !strings.HasPrefix(line, ":") {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				event = value
			case "data":
				data = append(data, []byte(value))
			}
		}
	}
}

func readNDJSON(r io.Reader, handle func(string, []byte) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), maxSSELineBytes+2)
	for scanner.Scan() {
		if len(scanner.Bytes()) > maxSSELineBytes {
			return fmt.Errorf("ndjson line exceeds %d bytes", maxSSELineBytes)
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) > 0 {
			if err := handle("", line); err != nil {
				return err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read ndjson stream: %w", err)
	}
	return nil
}

func streamFieldValue(payload any, field StreamFieldRule) (any, bool) {
	if field.From == "" {
		return field.Value, true
	}
	return streamValue(payload, field.From)
}

func streamValue(payload any, path string) (any, bool) {
	if path == "$" {
		return payload, true
	}
	return getNestedPath(payload, path)
}

func reduceStreamField(collected map[string]any, field StreamFieldRule, value any) error {
	existing, exists := getNestedPath(collected, field.To)
	switch field.Reduce {
	case "first":
		if exists {
			return nil
		}
	case "last":
	case "concat":
		part, ok := value.(string)
		if !ok {
			return fmt.Errorf("stream field %q concat value is %T, want string", field.To, value)
		}
		if exists {
			prefix, ok := existing.(string)
			if !ok {
				return fmt.Errorf("stream field %q concat target is %T, want string", field.To, existing)
			}
			value = prefix + part
		}
	case "append":
		items := []any{}
		if exists {
			var ok bool
			items, ok = existing.([]any)
			if !ok {
				return fmt.Errorf("stream field %q append target is %T, want array", field.To, existing)
			}
		}
		value = append(items, value)
	default:
		return fmt.Errorf("stream field %q has unsupported reducer %q", field.To, field.Reduce)
	}
	if err := setNestedPath(collected, field.To, value); err != nil {
		return fmt.Errorf("stream field %q: %w", field.To, err)
	}
	return nil
}

func writeStreamValue(w io.Writer, value any) error {
	if text, ok := value.(string); ok {
		_, err := io.WriteString(w, text)
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func streamEventError(event string, payload any) error {
	detail := "stream event reported an API error"
	for _, path := range []string{"message", "error.message", "error"} {
		if value, ok := getNestedPath(payload, path); ok {
			if text, ok := value.(string); ok && text != "" {
				detail = text
				break
			}
		}
	}
	err := NewError(CodeAPIError, ExitAPIError, "API stream reported an error", "inspect the API error and the request before continuing", &streamEventFailure{detail: detail})
	err.Detail = sanitizeErrorDetail(detail)
	return err
}

type streamEventFailure struct{ detail string }

func (*streamEventFailure) Error() string { return "API stream reported an error" }
