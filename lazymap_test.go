// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package celexp

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/ext"
	"cel.dev/cel-go/test/proto3pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// counted returns a fact func that counts its calls.
func counted(n *atomic.Int32, v any) func() (any, error) {
	return func() (any, error) { n.Add(1); return v, nil }
}

func lazyRootDecls() []VarDecl {
	return []VarDecl{NewVarDecl("_", cel.MapType(cel.StringType, cel.DynType))}
}

func lazyRootEnv(extra ...cel.EnvOption) []cel.EnvOption {
	return append([]cel.EnvOption{cel.Variable("_", cel.MapType(cel.StringType, cel.DynType))}, extra...)
}

func evalLazy(t *testing.T, expr string, root any) (bool, error) {
	t.Helper()
	prog, err := Expression(expr).CompileWithVarDecls(lazyRootDecls())
	require.NoError(t, err)
	return prog.EvalBool(context.Background(), map[string]any{"_": root})
}

func TestLazyMap_PerKeyLaziness(t *testing.T) {
	tests := []struct {
		expr     string
		want     bool
		wantA    int32
		wantB    int32
		wantMore int32
	}{
		{expr: `_.a == 1`, want: true, wantA: 1},
		{expr: `_["b"] == "x"`, want: true, wantB: 1},
		{expr: `_.a == 1 && _.a + 1 == 2`, want: true, wantA: 1}, // memoized
		{expr: `_.a == 2 && _.b == "x"`, want: false, wantA: 1},  // short-circuit
		{expr: `_.a == 1 || _.b == "x"`, want: true, wantA: 1},
		{expr: `has(_.a) && 'b' in _ && !has(_.zzz) && size(_) == 3`, want: true},
		{expr: `_.more.list[1] == 2 && _.more.m.k == "v"`, want: true, wantMore: 1},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			var a, b, more atomic.Int32
			root := LazyMap{
				"a":    counted(&a, 1),
				"b":    counted(&b, "x"),
				"more": counted(&more, map[string]any{"list": []int{1, 2}, "m": map[string]string{"k": "v"}}),
			}
			got, err := evalLazy(t, tt.expr, root)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantA, a.Load(), "a calls")
			assert.Equal(t, tt.wantB, b.Load(), "b calls")
			assert.Equal(t, tt.wantMore, more.Load(), "more calls")
		})
	}
}

func TestLazyMap_ValueKinds(t *testing.T) {
	root := LazyMap{
		"plain": 5,
		"any":   func() any { return "s" },
		"nested": LazyMap{
			"deep": func() (any, error) { return true, nil },
		},
		"inMap": map[string]any{"lm": LazyMap{"k": func() any { return 7 }}},
	}
	got, err := evalLazy(t, `_.plain == 5 && _.any == "s" && _.nested.deep && _.inMap.lm.k == 7`, root)
	require.NoError(t, err)
	assert.True(t, got)
}

func TestLazyMap_CyclicVarMap(t *testing.T) {
	m := map[string]any{"a": 1, "lm": LazyMap{"k": func() any { return 2 }}}
	m["self"] = m
	prog, err := Expression(`m.a == 1 && m.self.lm.k == 2 && m.self.self.lm.k == 2`).CompileWithVarDecls([]VarDecl{NewVarDecl("m", cel.DynType)})
	require.NoError(t, err)
	got, err := prog.EvalBool(context.Background(), map[string]any{"m": m})
	require.NoError(t, err)
	assert.True(t, got)
	assert.IsType(t, LazyMap{}, m["lm"], "caller's map not modified")
}

func TestLazyMap_SharedAcrossAliases(t *testing.T) {
	var x atomic.Int32
	lm := LazyMap{"x": counted(&x, 1)}
	prog, err := Expression(`a.x == b.x && c.lm.x == 1`).CompileWithVarDecls([]VarDecl{
		NewVarDecl("a", cel.DynType), NewVarDecl("b", cel.DynType), NewVarDecl("c", cel.DynType),
	})
	require.NoError(t, err)
	got, err := prog.EvalBool(context.Background(), map[string]any{"a": lm, "b": lm, "c": map[string]any{"lm": lm}})
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, int32(1), x.Load())
}

type customFact struct{ s string }

// prefixAdapter adapts customFact to a string with its prefix.
type prefixAdapter string

func (p prefixAdapter) NativeToValue(v any) ref.Val {
	if c, ok := v.(customFact); ok {
		return types.String(string(p) + c.s)
	}
	return types.DefaultTypeAdapter.NativeToValue(v)
}

// A cache hit built with another adapter must adapt lazy and eager values
// with the same (cached program's) adapter.
func TestLazyMap_CachedAdapterConsistency(t *testing.T) {
	cache := NewProgramCache(10)
	decls := func(a prefixAdapter) []cel.EnvOption {
		return lazyRootEnv(cel.Variable("x", cel.DynType), cel.CustomTypeAdapter(a))
	}
	vars := map[string]any{"x": customFact{"v"}, "_": LazyMap{"f": func() any { return customFact{"v"} }}}
	for _, a := range []prefixAdapter{"A:", "B:"} {
		prog, err := Expression(`x == _.f && _.f == "`+string(a)+`v"`).Compile(decls(a), WithCache(cache))
		require.NoError(t, err)
		got, err := prog.EvalBool(context.Background(), vars)
		require.NoError(t, err)
		assert.True(t, got, "adapter %s", a)
	}
	// Same expression with a second adapter must not reuse the first's program.
	for _, a := range []prefixAdapter{"A:", "B:"} {
		prog, err := Expression(`_.f == "A:v"`).Compile(decls(a), WithCache(cache))
		require.NoError(t, err)
		got, err := prog.EvalBool(context.Background(), vars)
		require.NoError(t, err)
		assert.Equal(t, a == "A:", got, "adapter %s honored", a)
	}
}

// wrappedRegistry is a custom type provider and adapter (not a *types.Registry).
type wrappedRegistry struct{ *types.Registry }

func TestLazyMap_CacheSkipsCustomAdapters(t *testing.T) {
	cache := NewProgramCache(10)
	compile := func(opts ...cel.EnvOption) {
		t.Helper()
		_, err := Expression(`_.f == 1`).Compile(lazyRootEnv(opts...), WithCache(cache))
		require.NoError(t, err)
	}
	// A separate types.Registry is a custom adapter too, as is any other type.
	reg, err := types.NewRegistry()
	require.NoError(t, err)
	compile(cel.CustomTypeAdapter(reg))
	compile(cel.CustomTypeAdapter(prefixAdapter("A:")))
	// One custom object installed as both provider and adapter.
	both := wrappedRegistry{reg}
	compile(cel.CustomTypeProvider(both), cel.CustomTypeAdapter(both))
	assert.Equal(t, 0, cache.Stats().Size, "custom adapters are never cached")

	compile()
	compile()
	st := cache.Stats()
	assert.Equal(t, 1, st.Size, "default adapter is cached")
	assert.Equal(t, uint64(1), st.Hits)
}

// With no envOpts the key carries no env; a factory env that supplies a
// custom adapter must neither be stored nor hit an entry stored earlier by a
// default-adapter compile under the same key.
func TestLazyMap_CacheSkipsFactoryCustomAdapter(t *testing.T) {
	setFactory := func(f func(context.Context, ...cel.EnvOption) (*cel.Env, error)) {
		envFactoryMu.Lock()
		envFactory, envFactoryInitialized = f, f != nil
		envFactoryMu.Unlock()
	}
	envFactoryMu.Lock()
	origFactory, origInitialized := envFactory, envFactoryInitialized
	envFactoryMu.Unlock()
	t.Cleanup(func() {
		envFactoryMu.Lock()
		envFactory, envFactoryInitialized = origFactory, origInitialized
		envFactoryMu.Unlock()
	})

	cache := NewProgramCache(10)
	setFactory(nil)
	_, err := Expression(`1 == 1`).Compile(nil, WithCache(cache))
	require.NoError(t, err)
	require.Equal(t, 1, cache.Stats().Size, "default compile is cached")

	setFactory(func(_ context.Context, opts ...cel.EnvOption) (*cel.Env, error) {
		return cel.NewEnv(append(opts, cel.CustomTypeAdapter(prefixAdapter("F:")))...)
	})
	for range 2 {
		r, err := Expression(`1 == 1`).Compile(nil, WithCache(cache))
		require.NoError(t, err)
		assert.Equal(t, prefixAdapter("F:"), r.adapter, "factory adapter used")
	}
	st := cache.Stats()
	assert.Equal(t, uint64(0), st.Hits, "no hit on the default-adapter entry")
	assert.Equal(t, 1, st.Size, "custom-adapter program not stored")
}

func TestLazyMap_NilAliases(t *testing.T) {
	var lm LazyMap
	prog, err := Expression(`a == b && size(a) == 0`).CompileWithVarDecls([]VarDecl{NewVarDecl("a", cel.DynType), NewVarDecl("b", cel.DynType)})
	require.NoError(t, err)
	got, err := prog.EvalBool(context.Background(), map[string]any{"a": lm, "b": lm})
	require.NoError(t, err)
	assert.True(t, got)
}

type customAdapter struct{}

func (customAdapter) NativeToValue(v any) ref.Val {
	if c, ok := v.(customFact); ok {
		return types.String("custom:" + c.s)
	}
	return types.DefaultTypeAdapter.NativeToValue(v)
}

func TestLazyMap_CustomAdapter(t *testing.T) {
	opts := lazyRootEnv(cel.CustomTypeAdapter(customAdapter{}))
	// Custom adapters bypass the cache, so both compiles build a program.
	for _, pass := range []string{"first compile", "second compile"} {
		t.Run(pass, func(t *testing.T) {
			prog, err := Expression(`_.f == "custom:x"`).Compile(opts)
			require.NoError(t, err)
			got, err := prog.EvalBool(context.Background(), map[string]any{"_": LazyMap{"f": func() any { return customFact{"x"} }}})
			require.NoError(t, err)
			assert.True(t, got)
		})
	}
}

func TestLazyMap_NestedLaziness(t *testing.T) {
	var outer, x, y atomic.Int32
	inner := LazyMap{"x": counted(&x, 1), "y": counted(&y, 2)}
	root := LazyMap{"inner": func() (any, error) { outer.Add(1); return inner, nil }}
	got, err := evalLazy(t, `has(_.inner.y) && _.inner.x == 1`, root)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, int32(1), outer.Load())
	assert.Equal(t, int32(1), x.Load())
	assert.Equal(t, int32(0), y.Load())

	// A LazyMap nested in an ordinary map, as a top-level var.
	x.Store(0)
	y.Store(0)
	prog, err := Expression(`facts.lm.y == 2`).CompileWithVarDecls([]VarDecl{NewVarDecl("facts", cel.DynType)})
	require.NoError(t, err)
	vars := map[string]any{"facts": map[string]any{"lm": inner}}
	got, err = prog.EvalBool(context.Background(), vars)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, int32(0), x.Load())
	assert.Equal(t, int32(1), y.Load())
	assert.IsType(t, LazyMap{}, vars["facts"].(map[string]any)["lm"], "caller's map not modified")
}

// A CEL error value from any fact shape (or given as a plain value) fails
// the evaluation instead of being absorbed by ||.
func TestLazyMap_RefValErrors(t *testing.T) {
	sentinel := errors.New("refval boom")
	errVal := types.WrapErr(sentinel)
	shapes := map[string]any{
		"func() ref.Val": func() ref.Val { return errVal },
		"func() any":     func() any { return errVal },
		"func() (any, error)": func() (any, error) {
			return errVal, nil
		},
		"plain value": errVal,
	}
	for name, bad := range shapes {
		t.Run(name, func(t *testing.T) {
			_, err := evalLazy(t, `_.bad || true`, LazyMap{"bad": bad})
			require.ErrorIs(t, err, sentinel, "lazy map error not absorbed by ||")
			assert.Contains(t, err.Error(), `lazy map key "bad"`)

			prog, err := Expression(`bad || true`).CompileWithVarDecls([]VarDecl{NewVarDecl("bad", cel.BoolType)})
			require.NoError(t, err)
			_, err = prog.EvalBool(context.Background(), map[string]any{"bad": bad})
			require.ErrorIs(t, err, sentinel, "top-level error not absorbed by ||")
		})
	}

	got, err := evalLazy(t, `_.ok`, LazyMap{"ok": func() ref.Val { return types.True }})
	require.NoError(t, err)
	assert.True(t, got)
}

// A Go value the CEL adapter cannot convert fails the evaluation instead of
// its adapter error being absorbed by ||.
func TestLazyMap_UnconvertibleValues(t *testing.T) {
	ch := make(chan int)
	shapes := map[string]any{
		"func() any":          func() any { return ch },
		"func() (any, error)": func() (any, error) { return ch, nil },
		"plain value":         ch,
	}
	for name, bad := range shapes {
		t.Run(name, func(t *testing.T) {
			_, err := evalLazy(t, `_.bad || true`, LazyMap{"bad": bad})
			require.Error(t, err, "lazy map adapter error not absorbed by ||")
			assert.Contains(t, err.Error(), `lazy map key "bad"`)

			prog, err := Expression(`bad || true`).CompileWithVarDecls([]VarDecl{NewVarDecl("bad", cel.BoolType)})
			require.NoError(t, err)
			_, err = prog.EvalBool(context.Background(), map[string]any{"bad": bad})
			require.Error(t, err, "top-level adapter error not absorbed by ||")
			assert.Contains(t, err.Error(), `variable "bad"`)

			ok, err := Expression(`true`).CompileWithVarDecls(nil)
			require.NoError(t, err)
			got, err := ok.EvalBool(context.Background(), map[string]any{"bad": bad})
			require.NoError(t, err, "unread unconvertible value is not an error")
			assert.True(t, got)
		})
	}
}

// A nil func of any fact shape fails cleanly when read, without calling it.
func TestLazyMap_NilFuncs(t *testing.T) {
	var fe func() (any, error)
	var fr func() ref.Val
	var fa func() any
	for name, nilFn := range map[string]any{"func() (any, error)": fe, "func() ref.Val": fr, "func() any": fa} {
		t.Run(name, func(t *testing.T) {
			_, err := evalLazy(t, `_.bad || true`, LazyMap{"bad": nilFn})
			require.ErrorIs(t, err, errNilFact)
			assert.Contains(t, err.Error(), `lazy map key "bad": nil func`)
			assert.NotContains(t, err.Error(), "internal error")

			prog, err := Expression(`bad || true`).CompileWithVarDecls([]VarDecl{NewVarDecl("bad", cel.BoolType)})
			require.NoError(t, err)
			_, err = prog.EvalBool(context.Background(), map[string]any{"bad": nilFn})
			require.ErrorIs(t, err, errNilFact)
			assert.Contains(t, err.Error(), `variable "bad": nil func`)
		})
	}
}

// The fail-closed guarantee covers each variable and LazyMap entry itself.
// Values nested inside an ordinary map an entry returns follow standard CEL
// semantics: || may absorb their errors. This pins that documented boundary
// so a change to it is deliberate.
func TestLazyMap_NestedPlainValuesFollowCEL(t *testing.T) {
	sentinel := errors.New("nested boom")
	nested := map[string]any{"bad": types.WrapErr(sentinel), "ch": make(chan int)}
	for _, expr := range []string{`_.obj.bad || true`, `_.obj.ch || true`} {
		got, err := evalLazy(t, expr, LazyMap{"obj": func() any { return nested }})
		require.NoError(t, err, expr)
		assert.True(t, got, expr)
	}

	// Wrapping the value in a LazyMap entry brings it under the guarantee.
	_, err := evalLazy(t, `_.obj.bad || true`, LazyMap{"obj": LazyMap{"bad": types.WrapErr(sentinel)}})
	require.ErrorIs(t, err, sentinel)
}

func TestLazyMap_Errors(t *testing.T) {
	sentinel := errors.New("boom")
	var ok atomic.Int32
	root := LazyMap{
		"bad": func() (any, error) { return nil, &factError{fact: "bad"} },
		"ok":  counted(&ok, true),
		"s":   func() (any, error) { return nil, sentinel },
	}

	_, err := evalLazy(t, `_.bad || _.ok`, root)
	require.Error(t, err, "error not absorbed by ||")
	var fe *factError
	require.ErrorAs(t, err, &fe)
	assert.Equal(t, "bad", fe.fact)

	_, err = evalLazy(t, `_.ok && _.s`, root)
	require.ErrorIs(t, err, sentinel)
	assert.Contains(t, err.Error(), `lazy map key "s"`)

	got, err := evalLazy(t, `_.ok || _.bad`, root)
	require.NoError(t, err, "unread erroring entry never runs")
	assert.True(t, got)

	got, err = evalLazy(t, `has(_.bad) && 'bad' in _`, root)
	require.NoError(t, err, "presence never runs the func")
	assert.True(t, got)
}

func TestLazyMap_ReuseAcrossEvaluations(t *testing.T) {
	prog, err := Expression(`_.v == want`).CompileWithVarDecls([]VarDecl{
		NewVarDecl("_", cel.MapType(cel.StringType, cel.DynType)),
		NewVarDecl("want", cel.IntType),
	})
	require.NoError(t, err)

	var v atomic.Int64
	root := LazyMap{"v": func() any { return v.Load() }}
	for i := int64(1); i <= 3; i++ {
		v.Store(i)
		got, err := prog.EvalBool(context.Background(), map[string]any{"_": root, "want": i})
		require.NoError(t, err)
		assert.True(t, got, "evaluation %d must see the current value", i)
	}
}

func TestLazyMap_Concurrent(t *testing.T) {
	prog, err := Expression(`_.a == n && _.b == n * 2`).CompileWithVarDecls([]VarDecl{
		NewVarDecl("_", cel.MapType(cel.StringType, cel.DynType)),
		NewVarDecl("n", cel.IntType),
	})
	require.NoError(t, err)

	var calls atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := range 50 {
		wg.Add(1)
		go func(n int64) {
			defer wg.Done()
			// A fresh LazyMap per goroutine: each evaluation resolves its
			// own entries exactly once.
			root := LazyMap{
				"a": func() (any, error) { calls.Add(1); return n, nil },
				"b": func() (any, error) { calls.Add(1); return n * 2, nil },
			}
			got, err := prog.EvalBool(context.Background(), map[string]any{"_": root, "n": n})
			if err == nil && !got {
				err = fmt.Errorf("n=%d: got false", n)
			}
			errs <- err
		}(int64(i))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(100), calls.Load())

	// One LazyMap shared by concurrent evaluations, with the map itself read
	// concurrently inside each (exists over the same entries).
	var shared atomic.Int32
	root := LazyMap{"a": counted(&shared, int64(1)), "b": counted(&shared, int64(2))}
	prog2, err := Expression(`_.exists(k, _[k] == 2) && _.a == 1`).CompileWithVarDecls(lazyRootDecls())
	require.NoError(t, err)
	var wg2 sync.WaitGroup
	for range 20 {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			got, err := prog2.EvalBool(context.Background(), map[string]any{"_": root})
			assert.NoError(t, err)
			assert.True(t, got)
		}()
	}
	wg2.Wait()
	assert.Equal(t, int32(40), shared.Load(), "each evaluation resolves each entry once")
}

func TestLazyMap_IterationAndEquality(t *testing.T) {
	var a, b atomic.Int32
	root := LazyMap{"a": counted(&a, 1), "b": counted(&b, 2)}

	got, err := evalLazy(t, `_.all(k, _[k] > 0)`, root)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, int32(1), a.Load(), "iteration resolves each entry once")
	assert.Equal(t, int32(1), b.Load())

	got, err = evalLazy(t, `_ == _ && _ != {} && {} != _ && !(_ == {"a": 1}) && [_] == [_]`, root)
	require.NoError(t, err)
	assert.True(t, got, "pointer identity, symmetric with map literals")
	assert.Equal(t, int32(1), a.Load(), "== resolves nothing further")

	bad := LazyMap{"e": func() (any, error) { return nil, errors.New("iter boom") }}
	_, err = evalLazy(t, `_.exists(k, k == "zzz")`, bad)
	require.ErrorContains(t, err, "iter boom", "iteration surfaces fact errors")
}

func TestLazyMap_OptionalAccess(t *testing.T) {
	var a, b atomic.Int32
	root := LazyMap{"a": counted(&a, 1), "b": counted(&b, 2)}
	prog, err := Expression(`_.?a.orValue(0) == 1 && !_[?"zz"].hasValue()`).Compile(lazyRootEnv(cel.OptionalTypes()))
	require.NoError(t, err)
	got, err := prog.EvalBool(context.Background(), map[string]any{"_": root})
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, int32(1), a.Load())
	assert.Equal(t, int32(0), b.Load())
}

// TestLazyMap_MapArgumentLimitation pins the documented limitation: passing
// the lazy map itself where cel-go needs a full map is an error, not a panic.
func TestLazyMap_MapArgumentLimitation(t *testing.T) {
	var a atomic.Int32
	root := LazyMap{"a": counted(&a, 1)}
	for _, expr := range []string{
		`_.exists(k, v, v == 1)`,
		`_.transformMap(k, v, v) == {}`,
	} {
		t.Run(expr, func(t *testing.T) {
			prog, err := Expression(expr).Compile(lazyRootEnv(ext.TwoVarComprehensions()))
			require.NoError(t, err)
			_, err = prog.EvalBool(context.Background(), map[string]any{"_": root})
			require.Error(t, err)
		})
	}
}

func TestLazyMap_NoConversion(t *testing.T) {
	var a atomic.Int32
	root := LazyMap{"a": counted(&a, 1)}
	ev := &lazyEval{adapter: types.DefaultTypeAdapter}
	mv := ev.bind(root).(*lazyMapVal)

	_, err := mv.ConvertToNative(reflect.TypeFor[map[string]any]())
	require.Error(t, err)
	assert.True(t, types.IsError(mv.ConvertToType(types.StringType)))
	assert.Equal(t, mv, mv.ConvertToType(types.MapType))
	assert.Equal(t, types.MapType, mv.ConvertToType(types.TypeType))
	assert.Equal(t, types.False, mv.Equal(types.NewStringInterfaceMap(types.DefaultTypeAdapter, map[string]any{"a": 1})))

	// Returning the whole map from an expression errors without resolving it.
	prog, err := Expression(`_`).CompileWithVarDecls(lazyRootDecls())
	require.NoError(t, err)
	_, err = prog.EvalBool(context.Background(), map[string]any{"_": root})
	require.ErrorContains(t, err, "returned a lazy map")
	act, _ := bindVars(map[string]any{"_": root}, nil)
	_, err = prog.EvalWithContext(context.Background(), act)
	require.ErrorContains(t, err, "returned a lazy map", "direct eval reports an error, not an error value")
	assert.Equal(t, int32(0), a.Load(), "no callbacks run")
}

// A cache hit must adapt lazy values with the registry the cached program was
// built with, matching how that program adapts eager values. Both compiles
// omit WithCacheScope and share the default scope, so the second compile hits
// the first entry and reuses its stored proto-aware registry.
func TestLazyMap_CacheHitRestoresAdapter(t *testing.T) {
	cache := NewProgramCache(10)
	msg := func() any { return &proto3pb.TestAllTypes{SingleInt64: 1} }
	vars := map[string]any{"x": msg(), "_": LazyMap{"f": msg}}
	withType := lazyRootEnv(cel.Variable("x", cel.DynType), cel.Types(&proto3pb.TestAllTypes{}))
	without := lazyRootEnv(cel.Variable("x", cel.DynType))
	for i, opts := range [][]cel.EnvOption{withType, without} {
		prog, err := Expression(`x == _.f`).Compile(opts, WithCache(cache))
		require.NoError(t, err)
		require.Equal(t, uint64(i), cache.Stats().Hits)
		got, err := prog.EvalBool(context.Background(), vars)
		require.NoError(t, err, "compile %d", i)
		assert.True(t, got, "compile %d", i)
	}
}

func TestLazyMap_WithCacheScopeIsolatesAdaptersAndProtoTypes(t *testing.T) {
	t.Run("distinct scopes isolate custom adapters and cache hits restore scoped adapter", func(t *testing.T) {
		cache := NewProgramCache(10)
		decls := func(a prefixAdapter) []cel.EnvOption {
			return lazyRootEnv(cel.Variable("x", cel.DynType), cel.CustomTypeAdapter(a))
		}
		vars := map[string]any{
			"x": customFact{"v"},
			"_": LazyMap{"f": func() any { return customFact{"v"} }},
		}

		progA1, err := Expression(`x == _.f && _.f == "A:v"`).Compile(decls("A:"), WithCache(cache), WithCacheScope("adapter-a"))
		require.NoError(t, err)
		got, err := progA1.EvalBool(context.Background(), vars)
		require.NoError(t, err)
		assert.True(t, got)

		// Second compile under the same scope hits the cache and restores prefixAdapter("A:").
		progA2, err := Expression(`x == _.f && _.f == "A:v"`).Compile(decls("A:"), WithCache(cache), WithCacheScope("adapter-a"))
		require.NoError(t, err)
		got, err = progA2.EvalBool(context.Background(), vars)
		require.NoError(t, err)
		assert.True(t, got)
		assert.Equal(t, prefixAdapter("A:"), progA2.adapter)

		// Different scope compiles and stores a separate entry with prefixAdapter("B:").
		progB, err := Expression(`x == _.f && _.f == "A:v"`).Compile(decls("B:"), WithCache(cache), WithCacheScope("adapter-b"))
		require.NoError(t, err)
		got, err = progB.EvalBool(context.Background(), vars)
		require.NoError(t, err)
		assert.False(t, got)

		st := cache.Stats()
		assert.Equal(t, 2, st.Size)
		assert.Equal(t, uint64(1), st.Hits)
		assert.Equal(t, uint64(2), st.Misses)
	})

	t.Run("compiling without proto type first does not poison scoped proto compile", func(t *testing.T) {
		cache := NewProgramCache(10)
		withoutProto := lazyRootEnv(cel.Variable("x", cel.DynType))
		withProto := lazyRootEnv(cel.Variable("x", cel.DynType), cel.Types(&proto3pb.TestAllTypes{}))

		plainProg, err := Expression(`x == _.f`).Compile(withoutProto, WithCache(cache), WithCacheScope("plain"))
		require.NoError(t, err)
		gotPlain, err := plainProg.EvalBool(context.Background(), map[string]any{
			"x": int64(7),
			"_": LazyMap{"f": func() any { return int64(7) }},
		})
		require.NoError(t, err)
		assert.True(t, gotPlain)

		msg := func() any { return &proto3pb.TestAllTypes{SingleInt64: 42} }
		protoVars := map[string]any{"x": msg(), "_": LazyMap{"f": msg}}

		protoProg1, err := Expression(`x == _.f`).Compile(withProto, WithCache(cache), WithCacheScope("proto3"))
		require.NoError(t, err)
		gotProto1, err := protoProg1.EvalBool(context.Background(), protoVars)
		require.NoError(t, err)
		assert.True(t, gotProto1)

		protoProg2, err := Expression(`x == _.f`).Compile(withProto, WithCache(cache), WithCacheScope("proto3"))
		require.NoError(t, err)
		gotProto2, err := protoProg2.EvalBool(context.Background(), protoVars)
		require.NoError(t, err)
		assert.True(t, gotProto2)

		st := cache.Stats()
		assert.Equal(t, 2, st.Size)
		assert.Equal(t, uint64(1), st.Hits)
		assert.Equal(t, uint64(2), st.Misses)
	})
}

func TestLazyMap_ConditionEvaluate(t *testing.T) {
	var a, b atomic.Int32
	root := LazyMap{"a": counted(&a, "prod"), "b": counted(&b, 1)}
	c := &Condition{Expr: exprPtr(`_.a == "prod" || _.b == 1`)}
	got, err := c.Evaluate(context.Background(), root)
	require.NoError(t, err)
	assert.True(t, got)
	assert.Equal(t, int32(1), a.Load())
	assert.Equal(t, int32(0), b.Load())

	got, err = c.EvaluateWithSelf(context.Background(), root, LazyMap{"x": counted(&b, 1)})
	require.NoError(t, err)
	assert.True(t, got)

	got, err = (&Condition{Expr: exprPtr(`size(_) == 2 && has(_.b) && __self.x == 1`)}).
		EvaluateWithSelf(context.Background(), root, LazyMap{"x": counted(&b, 1)})
	require.NoError(t, err, "dyn-declared root dispatches size/has at runtime")
	assert.True(t, got)
}
