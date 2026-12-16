package render

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/lathe-cli/lathe/pkg/runtime"
)

func goLiteral(value any) (string, error) {
	return goLiteralWithDefsVar(value, false, "")
}

func goElemLiteralWithDefsVar(value any, defsVar string) (string, error) {
	return goLiteralWithDefsVar(value, true, defsVar)
}

func goLiteralWithDefsVar(value any, elideType bool, defsVar string) (string, error) {
	var b strings.Builder
	err := writeLiteral(&b, reflect.ValueOf(value), elideType, defsVar)
	return b.String(), err
}

func writeLiteral(b *strings.Builder, value reflect.Value, elideType bool, defsVar string) error {
	if !value.IsValid() {
		b.WriteString("nil")
		return nil
	}
	switch value.Kind() {
	case reflect.Pointer:
		if value.IsNil() {
			b.WriteString("nil")
			return nil
		}
		if elideType && value.Elem().Kind() == reflect.Struct {
			return writeLiteral(b, value.Elem(), true, defsVar)
		}
		b.WriteByte('&')
		return writeLiteral(b, value.Elem(), false, defsVar)
	case reflect.Struct:
		if elideType {
			b.WriteString("{\n")
		} else {
			fmt.Fprintf(b, "%s{\n", value.Type())
		}
		for i := 0; i < value.NumField(); i++ {
			field := value.Field(i)
			if field.IsZero() || (field.Kind() == reflect.Slice || field.Kind() == reflect.Map) && field.Len() == 0 {
				continue
			}
			name := value.Type().Field(i).Name
			fmt.Fprintf(b, "%s: ", name)
			if name == "Strategy" && value.Type() == reflect.TypeFor[runtime.PaginationHint]() && field.String() == runtime.PaginationStrategyPage {
				b.WriteString("runtime.PaginationStrategyPage,\n")
				continue
			}
			if name == "Defs" && value.Type() == reflect.TypeFor[runtime.RequestBody]() && defsVar != "" {
				b.WriteString(defsVar)
				b.WriteString(",\n")
				continue
			}
			if err := writeLiteral(b, field, false, defsVar); err != nil {
				return err
			}
			b.WriteString(",\n")
		}
		b.WriteByte('}')
	case reflect.Slice, reflect.Map:
		if value.IsNil() {
			b.WriteString("nil")
			return nil
		}
		if value.Kind() == reflect.Slice && value.Type().Elem().Kind() == reflect.Uint8 {
			fmt.Fprintf(b, "[]byte(%q)", value.Bytes())
			return nil
		}
		elemType := value.Type().Elem()
		elemElide := elemType.Kind() == reflect.Struct || (elemType.Kind() == reflect.Pointer && elemType.Elem().Kind() == reflect.Struct)
		fmt.Fprintf(b, "%s{", value.Type())
		if value.Kind() == reflect.Map {
			keys := value.MapKeys()
			sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
			for _, key := range keys {
				fmt.Fprintf(b, "%q: ", key.String())
				if err := writeLiteral(b, value.MapIndex(key), elemElide, defsVar); err != nil {
					return err
				}
				b.WriteByte(',')
			}
		} else {
			for i := 0; i < value.Len(); i++ {
				if err := writeLiteral(b, value.Index(i), elemElide, defsVar); err != nil {
					return err
				}
				b.WriteByte(',')
			}
		}
		b.WriteByte('}')
	case reflect.String, reflect.Bool, reflect.Int:
		fmt.Fprintf(b, "%#v", value.Interface())
	default:
		return fmt.Errorf("unsupported generated literal type %s", value.Type())
	}
	return nil
}
