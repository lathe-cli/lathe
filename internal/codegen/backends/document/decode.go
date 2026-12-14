package document

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/diagnostic"
)

type nodeUnmarshaler interface {
	UnmarshalDocument(*Node) diagnostic.Collection
}

func Decode(node *Node, target any) diagnostic.Collection {
	return decodeValue(node, reflect.ValueOf(target).Elem())
}

func decodeValue(n *Node, dst reflect.Value) diagnostic.Collection {
	if n.Null() {
		return nil
	}
	if dst.Kind() == reflect.Pointer {
		dst.Set(reflect.New(dst.Type().Elem()))
		return decodeValue(n, dst.Elem())
	}
	if dst.CanAddr() {
		if custom, ok := dst.Addr().Interface().(nodeUnmarshaler); ok {
			return custom.UnmarshalDocument(n)
		}
		if _, ok := dst.Addr().Interface().(json.Unmarshaler); ok {
			return decodeScalar(n, dst)
		}
	}
	var diags diagnostic.Collection
	switch dst.Kind() {
	case reflect.Interface:
		if n.Fields() != nil {
			var value map[string]any
			diags = Decode(n, &value)
			dst.Set(reflect.ValueOf(value))
		} else if n.Items() != nil {
			var value []any
			diags = Decode(n, &value)
			dst.Set(reflect.ValueOf(value))
		} else if _, ok := n.Value.(json.Number); ok {
			return decodeScalar(n, dst)
		} else {
			dst.Set(reflect.ValueOf(n.Value))
		}
	case reflect.Struct:
		if n.Fields() == nil {
			diags.Add(n.Position, "expected an object")
			return diags
		}
		for i := 0; i < dst.NumField(); i++ {
			field := dst.Type().Field(i)
			if !field.IsExported() {
				continue
			}
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			diags = append(diags, decodeValue(n.Get(name), dst.Field(i))...)
		}
	case reflect.Map:
		if n.Fields() == nil {
			diags.Add(n.Position, "expected an object")
			return diags
		}
		dst.Set(reflect.MakeMap(dst.Type()))
		for _, key := range slices.Sorted(maps.Keys(n.Fields())) {
			child := reflect.New(dst.Type().Elem()).Elem()
			diags = append(diags, decodeValue(n.Get(key), child)...)
			dst.SetMapIndex(reflect.ValueOf(key), child)
		}
	case reflect.Slice:
		if n.Items() == nil {
			diags.Add(n.Position, "expected an array")
			return diags
		}
		dst.Set(reflect.MakeSlice(dst.Type(), len(n.Items()), len(n.Items())))
		for i, child := range n.Items() {
			diags = append(diags, decodeValue(child, dst.Index(i))...)
		}
	default:
		return decodeScalar(n, dst)
	}
	return diags
}

func decodeScalar(n *Node, dst reflect.Value) diagnostic.Collection {
	if dst.Kind() == reflect.String && n.yamlText != nil {
		dst.SetString(*n.yamlText)
		return nil
	}
	var diags diagnostic.Collection
	data, err := json.Marshal(n)
	if err == nil {
		err = json.Unmarshal(data, dst.Addr().Interface())
	}
	if err != nil {
		diags.Add(n.Position, "%v", err)
	}
	return diags
}
