// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package conversion

import (
	"encoding/json"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListToStringSlice(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		expected    []string
		expectError bool
		errorMsg    string
	}{
		{
			name:     "empty list",
			input:    "[]",
			expected: []string{},
		},
		{
			name:     "single element",
			input:    "['hello']",
			expected: []string{"hello"},
		},
		{
			name:     "multiple elements",
			input:    "['foo', 'bar', 'baz']",
			expected: []string{"foo", "bar", "baz"},
		},
		{
			name:     "empty strings",
			input:    "['', 'hello', '']",
			expected: []string{"", "hello", ""},
		},
		{
			name:     "special characters",
			input:    "['hello-world', 'foo_bar', 'test@example.com']",
			expected: []string{"hello-world", "foo_bar", "test@example.com"},
		},
		{
			name:        "list with integers",
			input:       "[1, 2, 3]",
			expectError: true,
			errorMsg:    "list contains non-string element of type int",
		},
		{
			name:        "mixed types",
			input:       "['hello', 42, 'world']",
			expectError: true,
			errorMsg:    "list contains non-string element of type int",
		},
		{
			name:        "list with booleans",
			input:       "['true', true]",
			expectError: true,
			errorMsg:    "list contains non-string element of type bool",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := cel.NewEnv()
			require.NoError(t, err)

			ast, issues := env.Compile(tt.input)
			require.Nil(t, issues)

			prg, err := env.Program(ast)
			require.NoError(t, err)

			out, _, err := prg.Eval(map[string]interface{}{})
			require.NoError(t, err)

			result, err := ListToStringSlice(out)
			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
				assert.Nil(t, result)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expected, result)
			}
		})
	}
}

func TestListToStringSlice_NonListInput(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		errorMsg string
	}{
		{
			name:     "string input",
			input:    "'hello'",
			errorMsg: "expected list, got string",
		},
		{
			name:     "integer input",
			input:    "42",
			errorMsg: "expected list, got int",
		},
		{
			name:     "boolean input",
			input:    "true",
			errorMsg: "expected list, got bool",
		},
		{
			name:     "map input",
			input:    "{'key': 'value'}",
			errorMsg: "expected list, got map",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := cel.NewEnv()
			require.NoError(t, err)

			ast, issues := env.Compile(tt.input)
			require.Nil(t, issues)

			prg, err := env.Program(ast)
			require.NoError(t, err)

			out, _, err := prg.Eval(map[string]interface{}{})
			require.NoError(t, err)

			result, err := ListToStringSlice(out)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.errorMsg)
			assert.Nil(t, result)
		})
	}
}

func TestListToStringSlice_DirectValues(t *testing.T) {
	t.Run("valid string list", func(t *testing.T) {
		listVal := types.DefaultTypeAdapter.NativeToValue([]string{"a", "b", "c"})
		result, err := ListToStringSlice(listVal)
		assert.NoError(t, err)
		assert.Equal(t, []string{"a", "b", "c"}, result)
	})

	t.Run("empty list", func(t *testing.T) {
		listVal := types.DefaultTypeAdapter.NativeToValue([]string{})
		result, err := ListToStringSlice(listVal)
		assert.NoError(t, err)
		assert.Equal(t, []string{}, result)
	})

	t.Run("non-list value", func(t *testing.T) {
		val := types.String("not a list")
		result, err := ListToStringSlice(val)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "expected list")
		assert.Nil(t, result)
	})
}

func BenchmarkListToStringSlice(b *testing.B) {
	env, _ := cel.NewEnv()
	ast, _ := env.Compile("['foo', 'bar', 'baz', 'qux', 'quux']")
	prg, _ := env.Program(ast)
	out, _, _ := prg.Eval(map[string]interface{}{})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ListToStringSlice(out)
	}
}

func TestToObject(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		expected    map[string]any
		expectError bool
		errorMsg    string
	}{
		{
			name:     "empty map",
			input:    "{}",
			expected: map[string]any{},
		},
		{
			name:  "simple string values",
			input: "{'name': 'John', 'city': 'NYC'}",
			expected: map[string]any{
				"name": "John",
				"city": "NYC",
			},
		},
		{
			name:  "mixed value types",
			input: "{'name': 'John', 'age': 30, 'active': true}",
			expected: map[string]any{
				"name":   "John",
				"age":    int64(30),
				"active": true,
			},
		},
		{
			name:  "nested map",
			input: "{'user': {'name': 'John', 'age': 30}}",
			expected: map[string]any{
				"user": map[ref.Val]ref.Val{},
			},
		},
		{
			name:  "map with list value",
			input: "{'tags': ['go', 'cel', 'test']}",
			expected: map[string]any{
				"tags": []ref.Val{},
			},
		},
		{
			name:  "map with null value",
			input: "{'value': null}",
			expected: map[string]any{
				"value": nil, // CEL null is normalized to Go nil, not coerced to 0
			},
		},
		{
			name:  "map with empty string",
			input: "{'key': ''}",
			expected: map[string]any{
				"key": "",
			},
		},
		{
			name:  "map with zero value",
			input: "{'count': 0}",
			expected: map[string]any{
				"count": int64(0),
			},
		},
		{
			name:        "non-map input - string",
			input:       "'not a map'",
			expectError: true,
			errorMsg:    "expected map, got string",
		},
		{
			name:        "non-map input - list",
			input:       "['foo', 'bar']",
			expectError: true,
			errorMsg:    "expected map, got list",
		},
		{
			name:        "non-map input - integer",
			input:       "42",
			expectError: true,
			errorMsg:    "expected map, got int",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := cel.NewEnv()
			require.NoError(t, err)

			ast, issues := env.Compile(tt.input)
			require.NoError(t, issues.Err())

			prg, err := env.Program(ast)
			require.NoError(t, err)

			out, _, err := prg.Eval(map[string]interface{}{})
			require.NoError(t, err)

			result, err := ToObject(out)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
				assert.Nil(t, result)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, result)
				// For simple types, compare directly
				for key, expectedVal := range tt.expected {
					actualVal, exists := result[key]
					assert.True(t, exists, "key %s should exist", key)
					// For complex types (nested maps, lists), just verify they exist
					switch expectedVal.(type) {
					case map[ref.Val]ref.Val, []ref.Val:
						assert.NotNil(t, actualVal)
					default:
						assert.Equal(t, expectedVal, actualVal, "value for key %s", key)
					}
				}
			}
		})
	}

	t.Run("direct call with nil", func(t *testing.T) {
		result, err := ToObject(types.NullValue)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "expected map")
		assert.Nil(t, result)
	})
}

func TestListToObjectSlice(t *testing.T) {
	tests := []struct {
		name         string
		input        string
		expectedLen  int
		validateFunc func(t *testing.T, result []map[string]any)
		expectError  bool
		errorMsg     string
	}{
		{
			name:        "empty list",
			input:       "[]",
			expectedLen: 0,
			validateFunc: func(t *testing.T, result []map[string]any) {
				assert.Empty(t, result)
			},
		},
		{
			name:        "single map",
			input:       "[{'name': 'John', 'age': 30}]",
			expectedLen: 1,
			validateFunc: func(t *testing.T, result []map[string]any) {
				assert.Equal(t, "John", result[0]["name"])
				assert.Equal(t, int64(30), result[0]["age"])
			},
		},
		{
			name:        "multiple maps",
			input:       "[{'name': 'John', 'age': 30}, {'name': 'Jane', 'age': 25}]",
			expectedLen: 2,
			validateFunc: func(t *testing.T, result []map[string]any) {
				assert.Equal(t, "John", result[0]["name"])
				assert.Equal(t, int64(30), result[0]["age"])
				assert.Equal(t, "Jane", result[1]["name"])
				assert.Equal(t, int64(25), result[1]["age"])
			},
		},
		{
			name:        "maps with different keys",
			input:       "[{'id': 1, 'type': 'user'}, {'name': 'Product', 'price': 99.99}]",
			expectedLen: 2,
			validateFunc: func(t *testing.T, result []map[string]any) {
				assert.Equal(t, int64(1), result[0]["id"])
				assert.Equal(t, "user", result[0]["type"])
				assert.Equal(t, "Product", result[1]["name"])
				assert.Equal(t, 99.99, result[1]["price"])
			},
		},
		{
			name:        "maps with empty maps",
			input:       "[{}, {'key': 'value'}, {}]",
			expectedLen: 3,
			validateFunc: func(t *testing.T, result []map[string]any) {
				assert.Empty(t, result[0])
				assert.Equal(t, "value", result[1]["key"])
				assert.Empty(t, result[2])
			},
		},
		{
			name:        "maps with null values",
			input:       "[{'value': null}, {'value': 'test'}]",
			expectedLen: 2,
			validateFunc: func(t *testing.T, result []map[string]any) {
				// CEL null is normalized to Go nil (not coerced to 0), while the
				// key remains present so has()-style presence checks stay faithful.
				actual, exists := result[0]["value"]
				assert.True(t, exists, "key 'value' should exist in first map")
				assert.Nil(t, actual, "null value should convert to Go nil")
				assert.Equal(t, "test", result[1]["value"])
			},
		},
		{
			name:        "list with non-map element - string",
			input:       "[{'key': 'value'}, 'not a map']",
			expectError: true,
			errorMsg:    "list contains non-map element",
		},
		{
			name:        "list with non-map element - integer",
			input:       "[{'key': 'value'}, 42]",
			expectError: true,
			errorMsg:    "list contains non-map element",
		},
		{
			name:        "list with non-map element - list",
			input:       "[{'key': 'value'}, ['nested', 'list']]",
			expectError: true,
			errorMsg:    "list contains non-map element",
		},
		{
			name:        "non-list input - map",
			input:       "{'key': 'value'}",
			expectError: true,
			errorMsg:    "expected list, got map",
		},
		{
			name:        "non-list input - string",
			input:       "'not a list'",
			expectError: true,
			errorMsg:    "expected list, got string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := cel.NewEnv()
			require.NoError(t, err)

			ast, issues := env.Compile(tt.input)
			require.NoError(t, issues.Err())

			prg, err := env.Program(ast)
			require.NoError(t, err)

			out, _, err := prg.Eval(map[string]interface{}{})
			require.NoError(t, err)

			result, err := ListToObjectSlice(out)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
				assert.Nil(t, result)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, result)
				assert.Len(t, result, tt.expectedLen)
				if tt.validateFunc != nil {
					tt.validateFunc(t, result)
				}
			}
		})
	}

	t.Run("direct call with nil", func(t *testing.T) {
		result, err := ListToObjectSlice(types.NullValue)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "expected list")
		assert.Nil(t, result)
	})
}

func BenchmarkToObject(b *testing.B) {
	env, _ := cel.NewEnv()
	ast, _ := env.Compile("{'name': 'John', 'age': 30, 'city': 'NYC', 'active': true}")
	prg, _ := env.Program(ast)
	out, _, _ := prg.Eval(map[string]interface{}{})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ToObject(out)
	}
}

func BenchmarkListToObjectSlice(b *testing.B) {
	env, _ := cel.NewEnv()
	ast, _ := env.Compile("[{'name': 'John', 'age': 30}, {'name': 'Jane', 'age': 25}, {'name': 'Bob', 'age': 35}]")
	prg, _ := env.Program(ast)
	out, _, _ := prg.Eval(map[string]interface{}{})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ListToObjectSlice(out)
	}
}

func evalCEL(t *testing.T, expr string) ref.Val {
	t.Helper()
	env, err := cel.NewEnv()
	require.NoError(t, err)
	ast, issues := env.Compile(expr)
	require.Nil(t, issues)
	prg, err := env.Program(ast)
	require.NoError(t, err)
	out, _, err := prg.Eval(map[string]interface{}{})
	require.NoError(t, err)
	return out
}

func TestCelValueToGo_Primitive(t *testing.T) {
	out := evalCEL(t, "'hello'")
	assert.Equal(t, "hello", CelValueToGo(out))
}

func TestCelValueToGo_Map(t *testing.T) {
	out := evalCEL(t, "{'key': 'value', 'num': 42}")
	result := CelValueToGo(out)
	m, ok := result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "value", m["key"])
}

func TestCelValueToGo_List(t *testing.T) {
	out := evalCEL(t, "['a', 'b', 'c']")
	result := CelValueToGo(out)
	lst, ok := result.([]any)
	require.True(t, ok)
	assert.Len(t, lst, 3)
	assert.Equal(t, "a", lst[0])
}

func TestCelValueToGo_NestedMap(t *testing.T) {
	out := evalCEL(t, "{'outer': {'inner': 'value'}}")
	result := CelValueToGo(out)
	m, ok := result.(map[string]any)
	require.True(t, ok)
	inner, ok := m["outer"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "value", inner["inner"])
}

func TestGoToCelValue_String(t *testing.T) {
	val := GoToCelValue("hello")
	assert.Equal(t, "hello", val.Value())
}

func TestGoToCelValue_Int(t *testing.T) {
	val := GoToCelValue(42)
	assert.NotNil(t, val)
}

func TestGoToCelValue_Bool(t *testing.T) {
	val := GoToCelValue(true)
	assert.NotNil(t, val)
}

func TestGoToCelValue_Nil(t *testing.T) {
	val := GoToCelValue(nil)
	assert.NotNil(t, val)
}

func TestNullSafeValue(t *testing.T) {
	t.Run("null converts to nil", func(t *testing.T) {
		assert.Nil(t, NullSafeValue(types.NullValue))
	})

	t.Run("nil ref.Val converts to nil", func(t *testing.T) {
		assert.Nil(t, NullSafeValue(nil))
	})

	t.Run("string passes through", func(t *testing.T) {
		assert.Equal(t, "hello", NullSafeValue(types.String("hello")))
	})

	t.Run("int passes through", func(t *testing.T) {
		assert.Equal(t, int64(42), NullSafeValue(types.Int(42)))
	})

	t.Run("bool passes through", func(t *testing.T) {
		assert.Equal(t, true, NullSafeValue(types.Bool(true)))
	})

	t.Run("double passes through", func(t *testing.T) {
		assert.InEpsilon(t, 3.14, NullSafeValue(types.Double(3.14)), 1e-9)
	})
}

func TestCelValueToGo_Null(t *testing.T) {
	out := evalCEL(t, "null")
	assert.Nil(t, CelValueToGo(out), "top-level null should convert to Go nil")
}

func TestCelValueToGo_MapWithNull(t *testing.T) {
	out := evalCEL(t, "{'a': null, 'b': 1}")
	result := CelValueToGo(out)
	m, ok := result.(map[string]any)
	require.True(t, ok)

	actual, exists := m["a"]
	assert.True(t, exists, "key 'a' should remain present")
	assert.Nil(t, actual, "null value must not be coerced to 0")
	assert.Equal(t, int64(1), m["b"])
}

func TestCelValueToGo_ListWithNull(t *testing.T) {
	out := evalCEL(t, "[1, null, 2]")
	result := CelValueToGo(out)
	lst, ok := result.([]any)
	require.True(t, ok)
	require.Len(t, lst, 3)
	assert.Equal(t, int64(1), lst[0])
	assert.Nil(t, lst[1], "null element must not be coerced to 0")
	assert.Equal(t, int64(2), lst[2])
}

func TestCelValueToGo_NestedNull(t *testing.T) {
	out := evalCEL(t, "{'outer': {'inner': null}}")
	result := CelValueToGo(out)
	m, ok := result.(map[string]any)
	require.True(t, ok)
	inner, ok := m["outer"].(map[string]any)
	require.True(t, ok)

	actual, exists := inner["inner"]
	assert.True(t, exists, "nested key should remain present")
	assert.Nil(t, actual, "nested null must not be coerced to 0")
}

func TestCelValueToGo_NonStringMapKeys(t *testing.T) {
	t.Run("cel map literal with int keys", func(t *testing.T) {
		out := evalCEL(t, "{80: 'http', 443: 'https'}")
		got, ok := CelValueToGo(out).(map[any]any)
		require.True(t, ok)
		assert.Equal(t, map[any]any{
			int64(80):  "http",
			int64(443): "https",
		}, got)
	})

	t.Run("nested non-string map keys inside string-keyed map", func(t *testing.T) {
		out := evalCEL(t, "{'ports': {80: 'http', '8080': 'alt'}, 'flags': {true: 'on', 1u: 'first'}}")
		outer, ok := CelValueToGo(out).(map[string]any)
		require.True(t, ok)
		assert.Equal(t, map[any]any{
			int64(80): "http",
			"8080":    "alt",
		}, outer["ports"])
		assert.Equal(t, map[any]any{
			true:      "on",
			uint64(1): "first",
		}, outer["flags"])
	})

	t.Run("native map[any]any round-trips through GoToCelValue and CelValueToGo", func(t *testing.T) {
		in := map[string]any{
			"ports": map[any]any{
				80:           "http",
				uint(443):    "https",
				float32(1.5): "ratio",
				"8080":       "alt",
			},
			"labels": map[any]any{
				"env": "prod",
			},
		}
		got, ok := CelValueToGo(GoToCelValue(in)).(map[string]any)
		require.True(t, ok)
		assert.Equal(t, map[any]any{
			int64(80):    "http",
			uint64(443):  "https",
			float64(1.5): "ratio",
			"8080":       "alt",
		}, got["ports"])
		assert.Equal(t, map[string]any{"env": "prod"}, got["labels"])
	})
}

func TestTryCelValueToGo_CyclesDepthBudgetAndKeyCollisions(t *testing.T) {
	t.Run("cyclic map[any]any and map[string]any and slice", func(t *testing.T) {
		anyCycle := map[any]any{}
		anyCycle[int64(1)] = anyCycle

		_, err := TryCelValueToGo(GoToCelValue(anyCycle))
		require.ErrorIs(t, err, ErrCyclicValue)
		require.NotPanics(t, func() {
			got := CelValueToGo(GoToCelValue(anyCycle))
			require.NotNil(t, got)
		})

		strCycle := map[string]any{}
		strCycle["self"] = strCycle
		_, err = TryCelValueToGo(GoToCelValue(strCycle))
		require.ErrorIs(t, err, ErrCyclicValue)
		require.NotPanics(t, func() {
			got := CelValueToGo(GoToCelValue(strCycle))
			require.NotNil(t, got)
		})

		sliceCycle := make([]any, 1)
		sliceCycle[0] = sliceCycle
		_, err = TryCelValueToGo(GoToCelValue(sliceCycle))
		require.ErrorIs(t, err, ErrCyclicValue)
		require.NotPanics(t, func() {
			got := CelValueToGo(GoToCelValue(sliceCycle))
			require.NotNil(t, got)
		})
	})

	t.Run("excessive depth and exponential shared dag rejected", func(t *testing.T) {
		var deep any = "leaf"
		for range maxConversionDepth + 5 {
			deep = map[string]any{"n": deep}
		}
		_, err := TryCelValueToGo(GoToCelValue(deep))
		require.ErrorIs(t, err, ErrMaxDepthExceeded)

		var dag any = map[string]any{"leaf": "v"}
		for range 25 {
			dag = map[string]any{"left": dag, "right": dag}
		}
		_, err = TryCelValueToGo(GoToCelValue(dag))
		require.ErrorIs(t, err, ErrBudgetExceeded)

		shared := map[string]any{"k": "v"}
		smallDAG, err := TryCelValueToGo(GoToCelValue(map[string]any{"a": shared, "b": shared}))
		require.NoError(t, err)
		assert.Equal(t, map[string]any{
			"a": map[string]any{"k": "v"},
			"b": map[string]any{"k": "v"},
		}, smallDAG)
	})

	t.Run("colliding normalized native keys rejected in strict mode and preserved in legacy mode", func(t *testing.T) {
		cases := []struct {
			name string
			in   map[any]any
		}{
			{
				name: "int and int64",
				in:   map[any]any{int(1): "a", int64(1): "b"},
			},
			{
				name: "uint and uint64",
				in:   map[any]any{uint(1): "a", uint64(1): "b"},
			},
			{
				name: "float32 and float64",
				in:   map[any]any{float32(1.5): "a", float64(1.5): "b"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := TryCelValueToGo(GoToCelValue(tc.in))
				require.ErrorIs(t, err, ErrDuplicateMapKey)

				legacy, ok := CelValueToGo(GoToCelValue(tc.in)).(map[any]any)
				require.True(t, ok)
				assert.Len(t, legacy, 2)
				for k, v := range tc.in {
					assert.Equal(t, v, legacy[k])
				}
			})
		}
	})
}

func BenchmarkCelValueToGo_NullMap(b *testing.B) {
	env, err := cel.NewEnv()
	require.NoError(b, err)
	ast, issues := env.Compile("{'a': null, 'b': 1, 'c': 'x', 'd': null, 'e': true}")
	require.NoError(b, issues.Err())
	prg, err := env.Program(ast)
	require.NoError(b, err)
	out, _, err := prg.Eval(map[string]interface{}{})
	require.NoError(b, err)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = CelValueToGo(out)
	}
}

func TestGoToCelValue_JSONTypes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    any
		wantType *cel.Type
		wantGo   any
		wantErr  bool
	}{
		{
			name:     "json.Number integer",
			input:    json.Number("42"),
			wantType: cel.IntType,
			wantGo:   int64(42),
		},
		{
			name:     "json.Number float",
			input:    json.Number("3.5"),
			wantType: cel.DoubleType,
			wantGo:   float64(3.5),
		},
		{
			name:     "json.Number overflowing int64 falls back to double",
			input:    json.Number("9223372036854775808"),
			wantType: cel.DoubleType,
			wantGo:   float64(9223372036854775808),
		},
		{
			name:     "json.RawMessage object with null",
			input:    json.RawMessage(`{"name":"app","nullable":null}`),
			wantType: cel.MapType(cel.DynType, cel.DynType),
			wantGo:   map[string]any{"name": "app", "nullable": nil},
		},
		{
			name:     "json.RawMessage null",
			input:    json.RawMessage(`null`),
			wantType: cel.NullType,
			wantGo:   nil,
		},
		{
			name:    "invalid json.Number returns CEL error",
			input:   json.Number("invalid"),
			wantErr: true,
		},
		{
			name:    "invalid json.RawMessage returns CEL error",
			input:   json.RawMessage(`{invalid`),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			celVal := GoToCelValue(tt.input)
			if tt.wantErr {
				require.True(t, types.IsError(celVal), "expected CEL error value, got %v (%T)", celVal, celVal)
				_, err := TryCelValueToGo(celVal)
				require.Error(t, err)
				return
			}
			require.False(t, types.IsError(celVal), "unexpected CEL error: %v", celVal)
			assert.Equal(t, tt.wantType.TypeName(), celVal.Type().TypeName())

			gotGo, err := TryCelValueToGo(celVal)
			require.NoError(t, err)
			assert.Equal(t, tt.wantGo, gotGo)
		})
	}
}
