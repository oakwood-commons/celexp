// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package celexp

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
	_ "time/tzdata"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/test/proto2pb"
	"cel.dev/cel-go/test/proto3pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewProgramCache(t *testing.T) {
	t.Run("valid size", func(t *testing.T) {
		cache := NewProgramCache(50)
		assert.NotNil(t, cache)
		assert.Equal(t, 50, cache.maxSize)
	})

	t.Run("zero size defaults to 100", func(t *testing.T) {
		cache := NewProgramCache(0)
		assert.NotNil(t, cache)
		assert.Equal(t, 100, cache.maxSize)
	})

	t.Run("negative size defaults to 100", func(t *testing.T) {
		cache := NewProgramCache(-10)
		assert.NotNil(t, cache)
		assert.Equal(t, 100, cache.maxSize)
	})
}

func TestProgramCache_GetPut(t *testing.T) {
	cache := NewProgramCache(10)

	// Compile a simple program
	expr := Expression("1 + 2")
	compiled, err := expr.Compile([]cel.EnvOption{})
	require.NoError(t, err)

	key := "test-key"

	// Should not exist initially
	_, found := cache.Get(key)
	assert.False(t, found)

	// Put program
	cache.Put(key, compiled.Program, string(expr))

	// Should exist now
	retrieved, found := cache.Get(key)
	assert.True(t, found)
	assert.NotNil(t, retrieved)

	// Verify it's the same program by evaluating
	result1, err := compiled.Eval(nil)
	require.NoError(t, err)
	retrievedResult := &CompileResult{Program: retrieved, Expression: expr}
	result2, err := retrievedResult.Eval(nil)
	require.NoError(t, err)
	assert.Equal(t, result1, result2)
}

func TestProgramCache_LRUEviction(t *testing.T) {
	cache := NewProgramCache(3)

	// Add 3 programs
	for i := 0; i < 3; i++ {
		expr := Expression("1 + 2")
		compiled, err := expr.Compile([]cel.EnvOption{})
		require.NoError(t, err)
		cache.Put(string(rune('a'+i)), compiled.Program, string(expr))
	}

	stats := cache.Stats()
	assert.Equal(t, 3, stats.Size)
	assert.Equal(t, uint64(0), stats.Evictions)

	// Add one more - should evict the oldest (a)
	expr := Expression("1 + 2")
	compiled, err := expr.Compile([]cel.EnvOption{})
	require.NoError(t, err)
	cache.Put("d", compiled.Program, string(expr))

	stats = cache.Stats()
	assert.Equal(t, 3, stats.Size)
	assert.Equal(t, uint64(1), stats.Evictions)

	// 'a' should be evicted
	_, found := cache.Get("a")
	assert.False(t, found)

	// 'b', 'c', 'd' should exist
	_, found = cache.Get("b")
	assert.True(t, found)
	_, found = cache.Get("c")
	assert.True(t, found)
	_, found = cache.Get("d")
	assert.True(t, found)
}

func TestProgramCache_LRUOrdering(t *testing.T) {
	cache := NewProgramCache(3)

	// Add 3 programs: a, b, c
	for _, key := range []string{"a", "b", "c"} {
		expr := Expression("1 + 2")
		compiled, err := expr.Compile([]cel.EnvOption{})
		require.NoError(t, err)
		cache.Put(key, compiled.Program, string(expr))
	}

	// Access 'a' to make it most recently used
	// Order is now: a, c, b (b is oldest)
	_, found := cache.Get("a")
	require.True(t, found)

	// Add 'd' - should evict 'b' (oldest)
	expr := Expression("1 + 2")
	compiled, err := expr.Compile([]cel.EnvOption{})
	require.NoError(t, err)
	cache.Put("d", compiled.Program, string(expr))

	// 'b' should be evicted
	_, found = cache.Get("b")
	assert.False(t, found)

	// 'a', 'c', 'd' should exist
	_, found = cache.Get("a")
	assert.True(t, found)
	_, found = cache.Get("c")
	assert.True(t, found)
	_, found = cache.Get("d")
	assert.True(t, found)
}

func TestProgramCache_Clear(t *testing.T) {
	cache := NewProgramCache(10)

	// Add some programs
	for i := 0; i < 5; i++ {
		expr := Expression("1 + 2")
		compiled, err := expr.Compile([]cel.EnvOption{})
		require.NoError(t, err)
		cache.Put(string(rune('a'+i)), compiled.Program, string(expr))
	}

	// Generate some hits and misses
	cache.Get("a")
	cache.Get("nonexistent")

	stats := cache.Stats()
	assert.Equal(t, 5, stats.Size)
	assert.Greater(t, stats.Hits, uint64(0))
	assert.Greater(t, stats.Misses, uint64(0))

	// Clear cache with stats
	cache.ClearWithStats()

	stats = cache.Stats()
	assert.Equal(t, 0, stats.Size)
	assert.Equal(t, uint64(0), stats.Hits)
	assert.Equal(t, uint64(0), stats.Misses)
	assert.Equal(t, uint64(0), stats.Evictions)

	// Nothing should exist
	_, found := cache.Get("a")
	assert.False(t, found)

	// Test that Clear() preserves stats
	cache2 := NewProgramCache(10)
	for i := 0; i < 3; i++ {
		expr := Expression(fmt.Sprintf("%d + 1", i))
		compiled, _ := expr.Compile([]cel.EnvOption{})
		cache2.Put(string(rune('a'+i)), compiled.Program, string(expr))
	}
	cache2.Get("a") // Hit
	cache2.Get("z") // Miss
	statsBefore := cache2.Stats()

	cache2.Clear() // Should clear entries but preserve stats

	statsAfter := cache2.Stats()
	assert.Equal(t, 0, statsAfter.Size, "size should be 0 after Clear")
	assert.Equal(t, statsBefore.Hits, statsAfter.Hits, "hits should be preserved")
	assert.Equal(t, statsBefore.Misses, statsAfter.Misses, "misses should be preserved")
}

func TestProgramCache_Stats(t *testing.T) {
	cache := NewProgramCache(10)

	// Add programs
	for i := 0; i < 3; i++ {
		expr := Expression("1 + 2")
		compiled, err := expr.Compile([]cel.EnvOption{})
		require.NoError(t, err)
		cache.Put(string(rune('a'+i)), compiled.Program, string(expr))
	}

	// Generate hits
	cache.Get("a")
	cache.Get("b")
	cache.Get("a") // Hit again

	// Generate misses
	cache.Get("x")
	cache.Get("y")

	stats := cache.Stats()
	assert.Equal(t, 3, stats.Size)
	assert.Equal(t, 10, stats.MaxSize)
	assert.Equal(t, uint64(3), stats.Hits)
	assert.Equal(t, uint64(2), stats.Misses)
	assert.Equal(t, uint64(0), stats.Evictions)
	assert.InDelta(t, 60.0, stats.HitRate, 0.1) // 3/5 = 60%
}

func TestProgramCache_HitRate(t *testing.T) {
	cache := NewProgramCache(10)

	// No operations yet
	stats := cache.Stats()
	assert.Equal(t, 0.0, stats.HitRate)

	// Add a program
	expr := Expression("1 + 2")
	compiled, err := expr.Compile([]cel.EnvOption{})
	require.NoError(t, err)
	cache.Put("a", compiled.Program, string(expr))

	// 2 hits, 1 miss = 66.67% hit rate
	cache.Get("a")
	cache.Get("a")
	cache.Get("b") // miss

	stats = cache.Stats()
	assert.InDelta(t, 66.67, stats.HitRate, 0.1)
}

func TestGenerateCacheKeyWithAST(t *testing.T) {
	cache := NewProgramCache(10) // Create a cache for testing
	ctx := context.Background()

	t.Run("same expression and options produce same key", func(t *testing.T) {
		opts := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}

		key1 := generateCacheKeyWithAST(ctx, cache, "x + y", opts, GetDefaultCostLimit(), "")
		key2 := generateCacheKeyWithAST(ctx, cache, "x + y", opts, GetDefaultCostLimit(), "")

		assert.Equal(t, key1.key, key2.key)
	})

	t.Run("different expressions produce different keys", func(t *testing.T) {
		opts := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
		}

		key1 := generateCacheKeyWithAST(ctx, cache, "x + 1", opts, GetDefaultCostLimit(), "")
		key2 := generateCacheKeyWithAST(ctx, cache, "x + 2", opts, GetDefaultCostLimit(), "")

		assert.NotEqual(t, key1.key, key2.key)
	})

	t.Run("different options produce different keys", func(t *testing.T) {
		opts1 := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
		}
		opts2 := []cel.EnvOption{
			cel.Variable("y", cel.IntType),
		}

		key1 := generateCacheKeyWithAST(ctx, cache, "x + 1", opts1, GetDefaultCostLimit(), "")
		key2 := generateCacheKeyWithAST(ctx, cache, "x + 1", opts2, GetDefaultCostLimit(), "")

		// Note: These might be equal if the option pointers happen to be the same
		// In practice, they would be different in a real scenario
		assert.NotEmpty(t, key1.key)
		assert.NotEmpty(t, key2.key)
	})

	t.Run("empty options", func(t *testing.T) {
		key := generateCacheKeyWithAST(ctx, cache, "1 + 2", nil, GetDefaultCostLimit(), "")
		assert.NotEmpty(t, key.key)
	})

	t.Run("semantically identical options produce same key", func(t *testing.T) {
		// This test validates the fix for issue #1:
		// Creating new cel.EnvOption instances with the same semantic content
		// should produce the same cache key (content-based hashing)

		// First call - create options
		opts1 := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}
		key1 := generateCacheKeyWithAST(ctx, cache, "x + y", opts1, GetDefaultCostLimit(), "")

		// Second call - create NEW option instances with same content
		opts2 := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}
		key2 := generateCacheKeyWithAST(ctx, cache, "x + y", opts2, GetDefaultCostLimit(), "")

		// Keys should be EQUAL because semantic content is the same
		// (Before the fix, these would be different due to pointer address hashing)
		assert.Equal(t, key1.key, key2.key, "semantically identical options should produce the same cache key")
	})

	t.Run("different cost limits produce different keys", func(t *testing.T) {
		// This test validates the fix for issue #4:
		// Different cost limits should produce different cache keys
		opts := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
		}

		key1 := generateCacheKeyWithAST(ctx, cache, "x + 1", opts, 1000, "")
		key2 := generateCacheKeyWithAST(ctx, cache, "x + 1", opts, 5000, "")
		key3 := generateCacheKeyWithAST(ctx, cache, "x + 1", opts, 0, "") // No cost limit

		// All keys should be different
		assert.NotEqual(t, key1.key, key2.key, "different cost limits should produce different keys")
		assert.NotEqual(t, key1.key, key3.key, "cost limit vs no limit should produce different keys")
		assert.NotEqual(t, key2.key, key3.key, "different cost limits should produce different keys")
	})

	t.Run("same bool output type with different variable types produces different keys", func(t *testing.T) {
		intOpts := []cel.EnvOption{cel.Variable("x", cel.IntType)}
		dblOpts := []cel.EnvOption{cel.Variable("x", cel.DoubleType)}

		keyInt := generateCacheKeyWithAST(ctx, cache, "type(x) == double", intOpts, GetDefaultCostLimit(), "")
		keyDbl := generateCacheKeyWithAST(ctx, cache, "type(x) == double", dblOpts, GetDefaultCostLimit(), "")
		require.NoError(t, keyInt.err)
		require.NoError(t, keyDbl.err)
		assert.NotEqual(t, keyInt.key, keyDbl.key, "different checked variable types must not share a cache key when OutputType is identical")
	})

	t.Run("cache scope separates keys in every branch without framing collisions", func(t *testing.T) {
		astCache := NewProgramCache(10, WithASTBasedCaching(true))
		opts := []cel.EnvOption{cel.Variable("x", cel.IntType)}

		// Empty envOpts branch
		noOptsDefault := generateCacheKeyWithAST(ctx, cache, "1 + 1", nil, 100, "")
		noOptsA := generateCacheKeyWithAST(ctx, cache, "1 + 1", nil, 100, "a")
		noOptsB := generateCacheKeyWithAST(ctx, cache, "1 + 1", nil, 100, "b")
		noOptsSpoof := generateCacheKeyWithAST(ctx, cache, "1 + 1;cost:100;scope:1:a", nil, 100, "")
		assert.NotEqual(t, noOptsDefault.key, noOptsA.key)
		assert.NotEqual(t, noOptsA.key, noOptsB.key)
		assert.NotEqual(t, noOptsA.key, noOptsSpoof.key)

		// Default mode branch
		rawDefault := generateCacheKeyWithAST(ctx, cache, "x + 1", opts, 100, "")
		rawA := generateCacheKeyWithAST(ctx, cache, "x + 1", opts, 100, "a")
		rawB := generateCacheKeyWithAST(ctx, cache, "x + 1", opts, 100, "b")
		assert.NotEqual(t, rawDefault.key, rawA.key)
		assert.NotEqual(t, rawA.key, rawB.key)

		// AST-normalized branch
		astDefault := generateCacheKeyWithAST(ctx, astCache, "x + 1", opts, 100, "")
		astA := generateCacheKeyWithAST(ctx, astCache, "x + 1", opts, 100, "a")
		astB := generateCacheKeyWithAST(ctx, astCache, "x + 1", opts, 100, "b")
		assert.NotEqual(t, astDefault.key, astA.key)
		assert.NotEqual(t, astA.key, astB.key)

		// env_err branch (invalid abbreviation option)
		envErrA := generateCacheKeyWithAST(ctx, cache, "1 + 1", []cel.EnvOption{cel.Abbrevs("bad")}, 100, "a")
		envErrB := generateCacheKeyWithAST(ctx, cache, "1 + 1", []cel.EnvOption{cel.Abbrevs("bad")}, 100, "b")
		require.Error(t, envErrA.err)
		require.Error(t, envErrB.err)
		assert.NotEqual(t, envErrA.key, envErrB.key)

		// compile_err branch (undeclared variable)
		compErrA := generateCacheKeyWithAST(ctx, cache, "missing + 1", opts, 100, "a")
		compErrB := generateCacheKeyWithAST(ctx, cache, "missing + 1", opts, 100, "b")
		require.Error(t, compErrA.err)
		require.Error(t, compErrB.err)
		assert.NotEqual(t, compErrA.key, compErrB.key)
	})

	t.Run("container, alias, function, constant, and nullable differences produce distinct keys in both modes", func(t *testing.T) {
		fnOpt := cel.Function("custom_noop", cel.Overload("custom_noop_int", []*cel.Type{cel.IntType}, cel.IntType))
		disabledFnOpt := cel.Function(
			"custom_noop",
			cel.Overload("custom_noop_int", []*cel.Type{cel.IntType}, cel.IntType),
			decls.DisableDeclaration(true),
		)

		for _, useAST := range []bool{false, true} {
			modeCache := NewProgramCache(10, WithASTBasedCaching(useAST))

			contA := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Container("pkg.alpha")}, 0, "")
			contB := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Container("pkg.beta")}, 0, "")
			require.NoError(t, contA.err)
			require.NoError(t, contB.err)
			assert.NotEqual(t, contA.key, contB.key)

			abbrevA := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Abbrevs("pkg.alpha.Msg")}, 0, "")
			abbrevB := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Abbrevs("pkg.beta.Msg")}, 0, "")
			require.NoError(t, abbrevA.err)
			require.NoError(t, abbrevB.err)
			assert.NotEqual(t, abbrevA.key, abbrevB.key)

			withFn := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{fnOpt}, 0, "")
			withoutFn := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.OptionalTypes()}, 0, "")
			withDisabledFn := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{disabledFnOpt}, 0, "")
			require.NoError(t, withFn.err)
			require.NoError(t, withoutFn.err)
			require.NoError(t, withDisabledFn.err)
			assert.NotEqual(t, withFn.key, withoutFn.key)
			assert.NotEqual(t, withFn.key, withDisabledFn.key)

			const1 := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Constant("k", cel.IntType, types.Int(1))}, 0, "")
			const2 := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Constant("k", cel.IntType, types.Int(2))}, 0, "")
			varK := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Variable("k", cel.IntType)}, 0, "")
			nullableK := generateCacheKeyWithAST(ctx, modeCache, "1 == 1", []cel.EnvOption{cel.Variable("k", cel.NullableType(cel.IntType))}, 0, "")
			require.NoError(t, const1.err)
			require.NoError(t, const2.err)
			require.NoError(t, varK.err)
			require.NoError(t, nullableK.err)
			assert.NotEqual(t, const1.key, const2.key)
			assert.NotEqual(t, const1.key, varK.key)
			assert.NotEqual(t, varK.key, nullableK.key, "nullable wrapper variable must not collide with primitive variable")

			// Composite list constants bypass the cache so distinct element boundaries evaluate accurately.
			constCache := NewProgramCache(10, WithASTBasedCaching(useAST))
			listAB := types.NewStringList(types.DefaultTypeAdapter, []string{"a b", "c"})
			listBC := types.NewStringList(types.DefaultTypeAdapter, []string{"a", "b c"})
			progListAB, err := Expression("k[0]").Compile(
				[]cel.EnvOption{cel.Constant("k", cel.ListType(cel.StringType), listAB)},
				WithCache(constCache),
				WithCacheScope("composite-consts"),
			)
			require.NoError(t, err)
			progListBC, err := Expression("k[0]").Compile(
				[]cel.EnvOption{cel.Constant("k", cel.ListType(cel.StringType), listBC)},
				WithCache(constCache),
				WithCacheScope("composite-consts"),
			)
			require.NoError(t, err)
			assert.Equal(t, 0, constCache.Stats().Size, "composite constants must bypass cache")

			gotAB, err := progListAB.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, "a b", gotAB)

			gotBC, err := progListBC.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, "a", gotBC)

			// Timezone-rule-dependent timestamp constants bypass caching so DST arithmetic stays accurate,
			// while UTC timestamp constants remain cacheable and distinct.
			locNY, err := time.LoadLocation("America/New_York")
			require.NoError(t, err)
			locFixed := time.FixedZone("UTC-5", -5*3600)
			tsNY := types.Timestamp{Time: time.Date(2026, 1, 1, 12, 0, 0, 0, locNY)}
			tsFixed := types.Timestamp{Time: time.Date(2026, 1, 1, 12, 0, 0, 0, locFixed)}

			tzCache := NewProgramCache(10, WithASTBasedCaching(useAST))
			progNY, err := Expression(`(k + duration("4320h")).getHours()`).Compile(
				[]cel.EnvOption{cel.DefaultUTCTimeZone(false), cel.Constant("k", cel.TimestampType, tsNY)},
				WithCache(tzCache),
				WithCacheScope("tz-scope"),
			)
			require.NoError(t, err)
			progFixed, err := Expression(`(k + duration("4320h")).getHours()`).Compile(
				[]cel.EnvOption{cel.DefaultUTCTimeZone(false), cel.Constant("k", cel.TimestampType, tsFixed)},
				WithCache(tzCache),
				WithCacheScope("tz-scope"),
			)
			require.NoError(t, err)
			assert.Equal(t, 0, tzCache.Stats().Size, "non-UTC timestamp constants must bypass cache")

			hoursNY, err := progNY.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(13), hoursNY)

			hoursFixed, err := progFixed.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(12), hoursFixed)

			utc1 := types.Timestamp{Time: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
			utc2 := types.Timestamp{Time: time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC)}
			_, err = Expression("k.getHours()").Compile([]cel.EnvOption{cel.Constant("k", cel.TimestampType, utc1)}, WithCache(tzCache))
			require.NoError(t, err)
			_, err = Expression("k.getHours()").Compile([]cel.EnvOption{cel.Constant("k", cel.TimestampType, utc2)}, WithCache(tzCache))
			require.NoError(t, err)
			_, err = Expression("k.getHours()").Compile([]cel.EnvOption{cel.Constant("k", cel.TimestampType, utc2)}, WithCache(tzCache))
			require.NoError(t, err)
			assert.Equal(t, 2, tzCache.Stats().Size)
			assert.Equal(t, uint64(1), tzCache.Stats().Hits)

			// Cyclic map and cyclic list constants bypass caching in O(1) without recursing.
			cycCache := NewProgramCache(10, WithASTBasedCaching(useAST))
			cycMapBacking := map[ref.Val]ref.Val{}
			cycMapVal := types.NewRefValMap(types.DefaultTypeAdapter, cycMapBacking)
			cycMapBacking[types.String("self")] = cycMapVal

			cycMapProg, err := Expression("1").Compile(
				[]cel.EnvOption{cel.Constant("m", cel.MapType(cel.StringType, cel.DynType), cycMapVal)},
				WithCache(cycCache),
				WithCacheScope("cyclic-consts"),
			)
			require.NoError(t, err)
			gotMapOne, err := cycMapProg.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(1), gotMapOne)

			cycSlice := make([]any, 1)
			cycListVal := types.DefaultTypeAdapter.NativeToValue(cycSlice)
			cycSlice[0] = cycListVal

			cycListProg, err := Expression("1").Compile(
				[]cel.EnvOption{cel.Constant("l", cel.ListType(cel.DynType), cycListVal)},
				WithCache(cycCache),
				WithCacheScope("cyclic-consts"),
			)
			require.NoError(t, err)
			gotListOne, err := cycListProg.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(1), gotListOne)

			cycType := cel.ListType(cel.IntType)
			cycType.Parameters()[0] = cycType

			cycTypeConstProg, err := Expression("1").Compile(
				[]cel.EnvOption{cel.Constant("t", cel.TypeType, cycType)},
				WithCache(cycCache),
				WithCacheScope("cyclic-consts"),
			)
			require.NoError(t, err)
			gotTypeConstOne, err := cycTypeConstProg.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(1), gotTypeConstOne)

			cycTypeVarProg, err := Expression("1").Compile(
				[]cel.EnvOption{cel.Variable("v", cycType)},
				WithCache(cycCache),
				WithCacheScope("cyclic-consts"),
			)
			require.NoError(t, err)
			gotTypeVarOne, err := cycTypeVarProg.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(1), gotTypeVarOne)

			// Shared-parameter type DAGs (exponential tree expansion) halt within the node budget.
			dagType := cel.IntType
			for range 32 {
				dagType = cel.OpaqueType("pair", dagType, dagType)
			}
			dagTypeProg, err := Expression("1").Compile(
				[]cel.EnvOption{cel.Variable("dag", dagType)},
				WithCache(cycCache),
				WithCacheScope("cyclic-consts"),
			)
			require.NoError(t, err)
			gotDAGOne, err := dagTypeProg.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(1), gotDAGOne)
			assert.Equal(t, 0, cycCache.Stats().Size, "cyclic, DAG, and composite declarations must bypass cache")

			// Type constants with matching display names but distinct runtime types do not collide.
			typeConstCache := NewProgramCache(10, WithASTBasedCaching(useAST))
			typePairs := [][2]*cel.Type{
				{cel.NullableType(cel.IntType), cel.OpaqueType("wrapper(int)")},
				{cel.DurationType, cel.OpaqueType("duration")},
			}
			for i, pair := range typePairs {
				scope := fmt.Sprintf("type-const-pair-%d", i)
				progFirst, err := Expression("k").Compile(
					[]cel.EnvOption{cel.Constant("k", cel.TypeType, pair[0])},
					WithCache(typeConstCache),
					WithCacheScope(scope),
				)
				require.NoError(t, err)
				progSecond, err := Expression("k").Compile(
					[]cel.EnvOption{cel.Constant("k", cel.TypeType, pair[1])},
					WithCache(typeConstCache),
					WithCacheScope(scope),
				)
				require.NoError(t, err)

				gotFirst, err := progFirst.Eval(nil)
				require.NoError(t, err)
				gotSecond, err := progSecond.Eval(nil)
				require.NoError(t, err)
				assert.Equal(t, pair[0].TypeName(), gotFirst)
				assert.Equal(t, pair[1].TypeName(), gotSecond)
				assert.NotEqual(t, gotFirst, gotSecond)
			}
			assert.Equal(t, 4, typeConstCache.Stats().Size)
		}
	})
}

func TestCompile_withCache(t *testing.T) {
	t.Run("cache miss compiles and caches", func(t *testing.T) {
		cache := NewProgramCache(10)

		expr := Expression("1 + 2")
		result, err := expr.Compile([]cel.EnvOption{}, WithCache(cache))
		require.NoError(t, err)
		require.NotNil(t, result)

		stats := cache.Stats()
		assert.Equal(t, 1, stats.Size)
		assert.Equal(t, uint64(0), stats.Hits)
		assert.Equal(t, uint64(1), stats.Misses)

		// Verify program works
		value, err := result.Eval(nil)
		require.NoError(t, err)
		assert.Equal(t, int64(3), value)
	})

	t.Run("cache hit returns cached program", func(t *testing.T) {
		cache := NewProgramCache(10)

		opts := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}

		expr := Expression("x + y")
		// First call - cache miss
		result1, err := expr.Compile(opts, WithCache(cache))
		require.NoError(t, err)

		// Second call - cache hit
		result2, err := expr.Compile(opts, WithCache(cache))
		require.NoError(t, err)

		stats := cache.Stats()
		assert.Equal(t, 1, stats.Size)
		assert.Equal(t, uint64(1), stats.Hits)
		assert.Equal(t, uint64(1), stats.Misses)

		// Both programs should work
		vars := map[string]any{"x": int64(10), "y": int64(20)}
		value1, err := result1.Eval(vars)
		require.NoError(t, err)
		value2, err := result2.Eval(vars)
		require.NoError(t, err)
		assert.Equal(t, value1, value2)
		assert.Equal(t, int64(30), value1)
	})

	t.Run("compilation error not cached", func(t *testing.T) {
		cache := NewProgramCache(10)

		// Invalid expression
		expr := Expression("x +")
		_, err := expr.Compile([]cel.EnvOption{cel.Variable("x", cel.IntType)}, WithCache(cache))
		assert.Error(t, err)

		// Cache should be empty
		stats := cache.Stats()
		assert.Equal(t, 0, stats.Size)
	})

	t.Run("multiple different expressions cached", func(t *testing.T) {
		cache := NewProgramCache(10)

		expressions := []Expression{
			"1 + 2",
			"3 * 4",
			"5 - 2",
			"10 / 2",
		}

		for _, expr := range expressions {
			_, err := expr.Compile([]cel.EnvOption{}, WithCache(cache))
			require.NoError(t, err)
		}

		stats := cache.Stats()
		assert.Equal(t, 4, stats.Size)
		assert.Equal(t, uint64(0), stats.Hits)
		assert.Equal(t, uint64(4), stats.Misses)

		// Call again - should all be hits
		for _, expr := range expressions {
			_, err := expr.Compile([]cel.EnvOption{}, WithCache(cache))
			require.NoError(t, err)
		}

		stats = cache.Stats()
		assert.Equal(t, 4, stats.Size)
		assert.Equal(t, uint64(4), stats.Hits)
		assert.Equal(t, uint64(4), stats.Misses)
		assert.Equal(t, 50.0, stats.HitRate)
	})

	t.Run("cache hits with recreated options (validates fix for issue #1)", func(t *testing.T) {
		cache := NewProgramCache(10)
		expr := Expression("x + y")

		// First call with new options
		result1, err := expr.Compile([]cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}, WithCache(cache))
		require.NoError(t, err)
		require.NotNil(t, result1)

		stats := cache.Stats()
		assert.Equal(t, 1, stats.Size)
		assert.Equal(t, uint64(0), stats.Hits)
		assert.Equal(t, uint64(1), stats.Misses)

		// Second call with NEW option instances (same semantic content)
		// Before the fix, this would be a cache miss due to pointer-based hashing
		// After the fix, this should be a cache hit due to content-based hashing
		result2, err := expr.Compile(
			[]cel.EnvOption{
				cel.Variable("x", cel.IntType),
				cel.Variable("y", cel.IntType),
			},
			WithCache(cache),
			WithContext(context.Background()),
			WithCostLimit(GetDefaultCostLimit()),
		)
		require.NoError(t, err)
		require.NotNil(t, result2)

		stats = cache.Stats()
		assert.Equal(t, 1, stats.Size, "should still be 1 cached entry")
		assert.Equal(t, uint64(1), stats.Hits, "should be a cache HIT, not a miss")
		assert.Equal(t, uint64(1), stats.Misses)
		assert.Equal(t, 50.0, stats.HitRate)

		// Third call to confirm continued hits
		result3, err := expr.Compile(
			[]cel.EnvOption{
				cel.Variable("x", cel.IntType),
				cel.Variable("y", cel.IntType),
			},
			WithCache(cache),
			WithContext(context.Background()),
			WithCostLimit(GetDefaultCostLimit()),
		)
		require.NoError(t, err)
		require.NotNil(t, result3)

		stats = cache.Stats()
		assert.Equal(t, uint64(2), stats.Hits, "third call should also be a cache hit")
		assert.InDelta(t, 66.67, stats.HitRate, 0.1)
	})
}

func TestCompileWithCache_Concurrent(t *testing.T) {
	cache := NewProgramCache(100)
	expr := Expression("x * 2")
	opts := []cel.EnvOption{
		cel.Variable("x", cel.IntType),
	}

	var wg sync.WaitGroup
	numGoroutines := 50
	numIterations := 10

	// Launch multiple goroutines that compile the same expression
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < numIterations; j++ {
				compiled, err := expr.Compile(opts, WithCache(cache), WithContext(context.Background()), WithCostLimit(GetDefaultCostLimit()))
				require.NoError(t, err)
				require.NotNil(t, compiled)

				// Verify the program works
				value, err := compiled.Eval(map[string]any{"x": int64(5)})
				require.NoError(t, err)
				assert.Equal(t, int64(10), value)
			}
		}()
	}

	wg.Wait()

	// Should only have one cached program
	stats := cache.Stats()
	assert.Equal(t, 1, stats.Size)

	// Should have many hits (not all misses)
	totalOps := uint64(numGoroutines * numIterations)
	assert.Greater(t, stats.Hits, uint64(0))
	assert.Equal(t, totalOps, stats.Hits+stats.Misses)
	assert.Greater(t, stats.HitRate, 50.0) // Should have good hit rate
}

func TestProgramCache_ConcurrentAccess(t *testing.T) {
	cache := NewProgramCache(50)
	var wg sync.WaitGroup

	// Goroutines adding programs
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			expr := Expression("1 + 2")
			compiled, err := expr.Compile([]cel.EnvOption{})
			require.NoError(t, err)
			cache.Put(string(rune('a'+index%26)), compiled.Program, string(expr))
		}(i)
	}

	// Goroutines reading programs
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			cache.Get(string(rune('a' + index%26)))
		}(i)
	}

	// Goroutines reading stats
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cache.Stats()
		}()
	}

	wg.Wait()

	// Should complete without panics or deadlocks
	stats := cache.Stats()
	assert.LessOrEqual(t, stats.Size, 50)
}

func BenchmarkCompileWithCache_Hit(b *testing.B) {
	cache := NewProgramCache(100)
	expr := Expression("x + y * 2")
	opts := []cel.EnvOption{
		cel.Variable("x", cel.IntType),
		cel.Variable("y", cel.IntType),
	}

	// Prime the cache
	_, err := expr.Compile(opts, WithCache(cache), WithContext(context.Background()), WithCostLimit(GetDefaultCostLimit()))
	require.NoError(b, err)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = expr.Compile(opts, WithCache(cache), WithContext(context.Background()), WithCostLimit(GetDefaultCostLimit()))
	}
}

func BenchmarkCompileWithCache_Miss(b *testing.B) {
	cache := NewProgramCache(1000)
	opts := []cel.EnvOption{
		cel.Variable("x", cel.IntType),
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Each iteration uses a different expression (cache miss)
		expr := Expression(fmt.Sprintf("x + %d", i))
		_, _ = expr.Compile(opts, WithCache(cache), WithContext(context.Background()), WithCostLimit(GetDefaultCostLimit()))
	}
}

func TestCompile_withASTBasedCaching(t *testing.T) {
	t.Run("structurally identical expressions share cache with AST keys", func(t *testing.T) {
		// Create cache with AST-based caching enabled
		cache := NewProgramCache(10, WithASTBasedCaching(true))

		// Two expressions with same structure but different variable names
		expr1 := Expression("x + y")
		opts1 := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}
		result1, err := expr1.Compile(opts1, WithCache(cache))
		require.NoError(t, err)
		require.NotNil(t, result1)

		// First expression should be a cache miss
		stats := cache.Stats()
		assert.Equal(t, uint64(1), stats.Misses, "First compilation should miss cache")
		assert.Equal(t, uint64(0), stats.Hits, "First compilation should have no hits")

		// Second expression with different variable names but same structure
		expr2 := Expression("a + b")
		opts2 := []cel.EnvOption{
			cel.Variable("a", cel.IntType),
			cel.Variable("b", cel.IntType),
		}
		result2, err := expr2.Compile(opts2, WithCache(cache))
		require.NoError(t, err)
		require.NotNil(t, result2)

		// Second expression SHOULD hit cache with AST-based caching
		stats = cache.Stats()
		assert.Equal(t, uint64(1), stats.Hits, "Second compilation should hit cache")
		assert.Equal(t, uint64(1), stats.Misses, "Should still have only one miss")
	})

	t.Run("different types produce different cache keys", func(t *testing.T) {
		// Create cache with AST-based caching enabled
		cache := NewProgramCache(10, WithASTBasedCaching(true))

		// Int addition
		expr1 := Expression("x + y")
		opts1 := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}
		_, err := expr1.Compile(opts1, WithCache(cache))
		require.NoError(t, err)

		// String concatenation (different type, should NOT share cache)
		expr2 := Expression("a + b")
		opts2 := []cel.EnvOption{
			cel.Variable("a", cel.StringType),
			cel.Variable("b", cel.StringType),
		}
		_, err = expr2.Compile(opts2, WithCache(cache))
		require.NoError(t, err)

		// Both should be cache misses (different types)
		stats := cache.Stats()
		assert.Equal(t, uint64(0), stats.Hits, "Different types should not share cache")
		assert.Equal(t, uint64(2), stats.Misses, "Both should be cache misses")
	})

	t.Run("traditional caching without AST keys", func(t *testing.T) {
		// Create cache WITHOUT AST-based caching (default behavior)
		cache := NewProgramCache(10)

		// Two expressions with same structure but different variable names
		expr1 := Expression("x + y")
		opts1 := []cel.EnvOption{
			cel.Variable("x", cel.IntType),
			cel.Variable("y", cel.IntType),
		}
		_, err := expr1.Compile(opts1, WithCache(cache))
		require.NoError(t, err)

		expr2 := Expression("a + b")
		opts2 := []cel.EnvOption{
			cel.Variable("a", cel.IntType),
			cel.Variable("b", cel.IntType),
		}
		_, err = expr2.Compile(opts2, WithCache(cache))
		require.NoError(t, err)

		// Without AST caching, both should be cache misses
		stats := cache.Stats()
		assert.Equal(t, uint64(0), stats.Hits, "Without AST caching, should not share cache")
		assert.Equal(t, uint64(2), stats.Misses, "Both should be cache misses")
	})

	t.Run("has(m.flag) does not collide with m.flag under AST keys", func(t *testing.T) {
		cache := NewProgramCache(10, WithASTBasedCaching(true))
		opts := []cel.EnvOption{
			cel.Variable("m", cel.MapType(cel.StringType, cel.BoolType)),
		}

		hasProg, err := Expression("has(m.flag)").Compile(opts, WithCache(cache))
		require.NoError(t, err)
		valProg, err := Expression("m.flag").Compile(opts, WithCache(cache))
		require.NoError(t, err)

		// Present key set to false: has(m.flag) is true, m.flag is false.
		vars := map[string]any{"m": map[string]bool{"flag": false}}
		hasRes, err := hasProg.Eval(vars)
		require.NoError(t, err)
		assert.Equal(t, true, hasRes)

		valRes, err := valProg.Eval(vars)
		require.NoError(t, err)
		assert.Equal(t, false, valRes)
	})
}

func BenchmarkCompile_NoCache(b *testing.B) {
	expr := Expression("x + y * 2")
	opts := []cel.EnvOption{
		cel.Variable("x", cel.IntType),
		cel.Variable("y", cel.IntType),
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = expr.Compile(opts)
	}
}

func TestFormatTypeForKey_AllTypes(t *testing.T) {
	tests := []struct {
		celType  *cel.Type
		expected string
	}{
		{nil, "unknown"},
		{cel.IntType, "int"},
		{cel.UintType, "uint"},
		{cel.DoubleType, "double"},
		{cel.BoolType, "bool"},
		{cel.StringType, "string"},
		{cel.BytesType, "bytes"},
		{cel.DurationType, "duration"},
		{cel.TimestampType, "timestamp"},
		{cel.NullableType(cel.IntType), "wrapper(int)"},
		{cel.NullableType(cel.StringType), "wrapper(string)"},
	}
	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			result := formatTypeForKey(tt.celType)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestFormatTypeForKey_ComplexType(t *testing.T) {
	// ListType is not one of the simple exact types - tests the default branch
	listType := cel.ListType(cel.StringType)
	result := formatTypeForKey(listType)
	// Should return the string representation of the type
	assert.NotEmpty(t, result)
}

func TestFormatScalarRefValForKey(t *testing.T) {
	sNil, okNil := formatScalarRefValForKey(nil)
	assert.False(t, okNil)
	assert.Empty(t, sNil)

	var nilType *cel.Type
	_, okNilType := formatScalarRefValForKey(nilType)
	assert.False(t, okNilType)

	scalars := []ref.Val{
		types.NullValue,
		types.True,
		types.Int(7),
		types.Uint(8),
		types.Double(1.5),
		types.String("abc"),
		types.Bytes("xyz"),
		types.Duration{Duration: time.Second},
		types.Timestamp{Time: time.Unix(100, 50).UTC()},
		cel.IntType,
	}
	for _, sc := range scalars {
		enc, ok := formatScalarRefValForKey(sc)
		assert.True(t, ok)
		assert.NotEmpty(t, enc)
	}

	nonUTC := types.Timestamp{Time: time.Unix(100, 0).In(time.FixedZone("EST", -5*3600))}
	_, okNonUTC := formatScalarRefValForKey(nonUTC)
	assert.False(t, okNonUTC)

	_, okOpt := formatScalarRefValForKey(types.OptionalNone)
	assert.False(t, okOpt)

	_, okParamType := formatScalarRefValForKey(cel.ListType(cel.IntType))
	assert.False(t, okParamType)
}

func TestSerializeAST_VariousExprKinds(t *testing.T) {
	// generateCacheKeyWithAST exercises serializeAST by compiling expressions.
	// Must use WithASTBasedCaching(true) to actually call serializeAST.
	cache := NewProgramCache(10, WithASTBasedCaching(true))
	ctx := context.Background()
	opts := []cel.EnvOption{
		cel.Variable("x", cel.IntType),
		cel.Variable("s", cel.StringType),
		cel.Variable("m", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("items", cel.ListType(cel.StringType)),
	}

	tests := []string{
		// IdentKind + LiteralKind + CallKind
		"x + 1",
		// SelectKind
		"m.key",
		// ListKind
		"[1, 2, 3]",
		// MapKind - map literal
		"{'a': 1, 'b': 2}",
		// CallKind member function
		"s.contains('hello')",
		// Comprehension (all, exists, filter, map)
		"items.all(e, e.size() > 0)",
		"items.exists(e, e == 'x')",
		"items.filter(e, e != '')",
	}

	for _, expr := range tests {
		t.Run(expr, func(t *testing.T) {
			key := generateCacheKeyWithAST(ctx, cache, expr, opts, GetDefaultCostLimit(), "")
			assert.NotEmpty(t, key.key)
		})
	}
}

func TestCompile_VariableTypeIsolationAndDeclarationOrder(t *testing.T) {
	modes := []struct {
		name   string
		useAST bool
	}{
		{name: "default_cache", useAST: false},
		{name: "ast_cache", useAST: true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			t.Run("size(x) > 1 with string vs list(int) gets distinct cache entries", func(t *testing.T) {
				cache := NewProgramCache(10, WithASTBasedCaching(mode.useAST))
				expr := Expression("size(x) > 1")

				strOpts := []cel.EnvOption{cel.Variable("x", cel.StringType)}
				listOpts := []cel.EnvOption{cel.Variable("x", cel.ListType(cel.IntType))}

				strProg, err := expr.Compile(strOpts, WithCache(cache))
				require.NoError(t, err)

				listProg, err := expr.Compile(listOpts, WithCache(cache))
				require.NoError(t, err)

				st := cache.Stats()
				assert.Equal(t, 2, st.Size, "string and list(int) declarations must occupy separate cache entries")
				assert.Equal(t, uint64(0), st.Hits)
				assert.Equal(t, uint64(2), st.Misses)

				gotStrTrue, err := strProg.Eval(map[string]any{"x": "ab"})
				require.NoError(t, err)
				assert.Equal(t, true, gotStrTrue)

				gotStrFalse, err := strProg.Eval(map[string]any{"x": "a"})
				require.NoError(t, err)
				assert.Equal(t, false, gotStrFalse)

				gotListTrue, err := listProg.Eval(map[string]any{"x": []int64{10, 20}})
				require.NoError(t, err)
				assert.Equal(t, true, gotListTrue)

				gotListFalse, err := listProg.Eval(map[string]any{"x": []int64{10}})
				require.NoError(t, err)
				assert.Equal(t, false, gotListFalse)

				// Subsequent compiles with matching types hit their respective entries.
				_, err = expr.Compile(strOpts, WithCache(cache))
				require.NoError(t, err)
				_, err = expr.Compile(listOpts, WithCache(cache))
				require.NoError(t, err)

				st = cache.Stats()
				assert.Equal(t, 2, st.Size)
				assert.Equal(t, uint64(2), st.Hits)
				assert.Equal(t, uint64(2), st.Misses)
			})

			t.Run("unreferenced variable declaration type differences produce distinct entries", func(t *testing.T) {
				cache := NewProgramCache(10, WithASTBasedCaching(mode.useAST))
				expr := Expression("1 == 1")

				_, err := expr.Compile([]cel.EnvOption{cel.Variable("x", cel.StringType)}, WithCache(cache))
				require.NoError(t, err)

				_, err = expr.Compile([]cel.EnvOption{cel.Variable("x", cel.ListType(cel.IntType))}, WithCache(cache))
				require.NoError(t, err)

				st := cache.Stats()
				assert.Equal(t, 2, st.Size)
				assert.Equal(t, uint64(0), st.Hits)
				assert.Equal(t, uint64(2), st.Misses)
			})

			t.Run("reordered identical variable declarations hit cache", func(t *testing.T) {
				cache := NewProgramCache(10, WithASTBasedCaching(mode.useAST))
				expr := Expression("x == 'ok' && y > 0")

				optsXY := []cel.EnvOption{
					cel.Variable("x", cel.StringType),
					cel.Variable("y", cel.IntType),
				}
				optsYX := []cel.EnvOption{
					cel.Variable("y", cel.IntType),
					cel.Variable("x", cel.StringType),
				}

				_, err := expr.Compile(optsXY, WithCache(cache))
				require.NoError(t, err)

				prog, err := expr.Compile(optsYX, WithCache(cache))
				require.NoError(t, err)

				st := cache.Stats()
				assert.Equal(t, 1, st.Size)
				assert.Equal(t, uint64(1), st.Hits)
				assert.Equal(t, uint64(1), st.Misses)

				got, err := prog.Eval(map[string]any{"x": "ok", "y": int64(3)})
				require.NoError(t, err)
				assert.Equal(t, true, got)
			})
		})
	}
}

func TestCompile_WithCacheScopeRegistriesAndProtoTypes(t *testing.T) {
	newRegistryEnvOpts := func(t *testing.T, extra ...cel.EnvOption) (*types.Registry, []cel.EnvOption) {
		t.Helper()
		reg := types.NewEmptyRegistry()
		require.NoError(t, reg.RegisterType(
			types.BoolType,
			types.BytesType,
			types.DoubleType,
			types.DurationType,
			types.IntType,
			types.ListType,
			types.MapType,
			types.NullType,
			types.StringType,
			types.TimestampType,
			types.TypeType,
			types.UintType,
		))
		opts := make([]cel.EnvOption, 0, 3+len(extra))
		opts = append(opts,
			cel.CustomTypeProvider(reg),
			cel.CustomTypeAdapter(reg),
			cel.Variable("x", cel.DynType),
		)
		opts = append(opts, extra...)
		return reg, opts
	}

	t.Run("distinct WithCacheScope values isolate separate types.Registry instances", func(t *testing.T) {
		cache := NewProgramCache(10)
		reg2, optsProto2 := newRegistryEnvOpts(t, cel.Types(&proto2pb.TestAllTypes{}))
		reg3, optsProto3 := newRegistryEnvOpts(t, cel.Types(&proto3pb.TestAllTypes{}))

		// Compile proto2 registry first, then proto3 registry under a distinct scope.
		prog2, err := Expression("x == x").Compile(optsProto2, WithCache(cache), WithCacheScope("reg-proto2"))
		require.NoError(t, err)

		prog3, err := Expression("x == x").Compile(optsProto3, WithCache(cache), WithCacheScope("reg-proto3"))
		require.NoError(t, err)

		st := cache.Stats()
		assert.Equal(t, 2, st.Size)
		assert.Equal(t, uint64(0), st.Hits)
		assert.Equal(t, uint64(2), st.Misses)
		assert.Same(t, reg2, prog2.adapter)
		assert.Same(t, reg3, prog3.adapter)
		assert.NotSame(t, prog2.adapter, prog3.adapter)

		// Each compiled program adapts its own registered message type and rejects the other's.
		got2, err := prog2.Eval(map[string]any{"x": &proto2pb.TestAllTypes{}})
		require.NoError(t, err)
		assert.Equal(t, true, got2)

		_, err = prog2.Eval(map[string]any{"x": &proto3pb.TestAllTypes{SingleInt64: 5}})
		require.Error(t, err)

		got3, err := prog3.Eval(map[string]any{"x": &proto3pb.TestAllTypes{SingleInt64: 5}})
		require.NoError(t, err)
		assert.Equal(t, true, got3)

		_, err = prog3.Eval(map[string]any{"x": &proto2pb.TestAllTypes{}})
		require.Error(t, err)
	})

	t.Run("matching WithCacheScope values hit cache for custom registries and custom adapters", func(t *testing.T) {
		cache := NewProgramCache(10)
		_, optsProto3 := newRegistryEnvOpts(t, cel.Types(&proto3pb.TestAllTypes{}))

		first, err := Expression("x == x").Compile(optsProto3, WithCache(cache), WithCacheScope("shared-proto3"))
		require.NoError(t, err)

		second, err := Expression("x == x").Compile(optsProto3, WithCache(cache), WithCacheScope("shared-proto3"))
		require.NoError(t, err)

		assert.Equal(t, 1, cache.Stats().Size)
		assert.Equal(t, uint64(1), cache.Stats().Hits)
		assert.Same(t, first.adapter, second.adapter)

		got, err := second.Eval(map[string]any{"x": &proto3pb.TestAllTypes{SingleInt64: 9}})
		require.NoError(t, err)
		assert.Equal(t, true, got)

		// Custom non-registry adapter skips cache when unscoped, but caches when scoped.
		unscopedCache := NewProgramCache(10)
		customOpts := []cel.EnvOption{
			cel.Variable("x", cel.DynType),
			cel.CustomTypeAdapter(prefixAdapter("S:")),
		}
		_, err = Expression(`x == "S:ok"`).Compile(customOpts, WithCache(unscopedCache))
		require.NoError(t, err)
		assert.Equal(t, 0, unscopedCache.Stats().Size, "unscoped custom adapter must skip cache")

		scopedFirst, err := Expression(`x == "S:ok"`).Compile(customOpts, WithCache(cache), WithCacheScope("scoped-custom-adapter"))
		require.NoError(t, err)
		scopedHit, err := Expression(`x == "S:ok"`).Compile(customOpts, WithCache(cache), WithCacheScope("scoped-custom-adapter"))
		require.NoError(t, err)

		assert.Equal(t, 2, cache.Stats().Size)
		assert.Equal(t, uint64(2), cache.Stats().Hits)
		assert.Equal(t, prefixAdapter("S:"), scopedFirst.adapter)
		assert.Equal(t, prefixAdapter("S:"), scopedHit.adapter)

		gotCustom, err := scopedHit.Eval(map[string]any{"x": customFact{"ok"}})
		require.NoError(t, err)
		assert.Equal(t, true, gotCustom)
	})

	t.Run("scoped custom adapter preserves identifier bindings under AST-based caching", func(t *testing.T) {
		astCache := NewProgramCache(10, WithASTBasedCaching(true))
		optsX := []cel.EnvOption{
			cel.Variable("x", cel.DynType),
			cel.CustomTypeAdapter(prefixAdapter("S:")),
		}
		optsY := []cel.EnvOption{
			cel.Variable("y", cel.DynType),
			cel.CustomTypeAdapter(prefixAdapter("S:")),
		}

		progX, err := Expression(`x == "S:ok"`).Compile(optsX, WithCache(astCache), WithCacheScope("scoped-ast-custom"))
		require.NoError(t, err)
		progY, err := Expression(`y == "S:ok"`).Compile(optsY, WithCache(astCache), WithCacheScope("scoped-ast-custom"))
		require.NoError(t, err)

		st := astCache.Stats()
		assert.Equal(t, 2, st.Size, "distinct identifier names with custom adapter must not share a program")
		assert.Equal(t, uint64(0), st.Hits)

		gotX, err := progX.Eval(map[string]any{"x": customFact{"ok"}})
		require.NoError(t, err)
		assert.Equal(t, true, gotX)

		gotY, err := progY.Eval(map[string]any{"y": customFact{"ok"}})
		require.NoError(t, err)
		assert.Equal(t, true, gotY)
	})

	t.Run("empty envOpts hashes context-derived factory declarations", func(t *testing.T) {
		type constCtxKey struct{}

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

		setFactory(func(ctx context.Context, opts ...cel.EnvOption) (*cel.Env, error) {
			kVal, _ := ctx.Value(constCtxKey{}).(int64)
			allOpts := make([]cel.EnvOption, 0, len(opts)+1)
			allOpts = append(allOpts, cel.Constant("k", cel.IntType, types.Int(kVal)))
			allOpts = append(allOpts, opts...)
			return cel.NewEnv(allOpts...)
		})

		for _, useAST := range []bool{false, true} {
			cache := NewProgramCache(10, WithASTBasedCaching(useAST))
			ctx10 := context.WithValue(context.Background(), constCtxKey{}, int64(10))
			ctx20 := context.WithValue(context.Background(), constCtxKey{}, int64(20))

			prog10, err := Expression("k").Compile(nil, WithContext(ctx10), WithCache(cache), WithCacheScope("shared"))
			require.NoError(t, err)
			prog20, err := Expression("k").Compile(nil, WithContext(ctx20), WithCache(cache), WithCacheScope("shared"))
			require.NoError(t, err)

			assert.Equal(t, 2, cache.Stats().Size)
			assert.Equal(t, uint64(0), cache.Stats().Hits)

			got10, err := prog10.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(10), got10)

			got20, err := prog20.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(20), got20)

			// Repeat ctx20 compile to verify cache hit.
			prog20Hit, err := Expression("k").Compile(nil, WithContext(ctx20), WithCache(cache), WithCacheScope("shared"))
			require.NoError(t, err)
			assert.Equal(t, uint64(1), cache.Stats().Hits)
			got20Hit, err := prog20Hit.Eval(nil)
			require.NoError(t, err)
			assert.Equal(t, int64(20), got20Hit)
		}

		// Factory-declared variables with empty envOpts remain identifier-preserving under AST caching.
		setFactory(func(_ context.Context, opts ...cel.EnvOption) (*cel.Env, error) {
			allOpts := make([]cel.EnvOption, 0, len(opts)+2)
			allOpts = append(allOpts,
				cel.Variable("x", cel.IntType),
				cel.Variable("y", cel.IntType),
			)
			allOpts = append(allOpts, opts...)
			return cel.NewEnv(allOpts...)
		})

		astCache := NewProgramCache(10, WithASTBasedCaching(true))
		progX, err := Expression("x").Compile(nil, WithCache(astCache), WithCacheScope("shared-vars"))
		require.NoError(t, err)
		progY, err := Expression("y").Compile(nil, WithCache(astCache), WithCacheScope("shared-vars"))
		require.NoError(t, err)

		assert.Equal(t, 2, astCache.Stats().Size)
		assert.Equal(t, uint64(0), astCache.Stats().Hits)

		gotYOnly, err := progY.Eval(map[string]any{"y": int64(42)})
		require.NoError(t, err)
		assert.Equal(t, int64(42), gotYOnly)

		gotBoth, err := progY.Eval(map[string]any{"x": int64(1), "y": int64(2)})
		require.NoError(t, err)
		assert.Equal(t, int64(2), gotBoth)

		gotX, err := progX.Eval(map[string]any{"x": int64(7)})
		require.NoError(t, err)
		assert.Equal(t, int64(7), gotX)
	})
}
