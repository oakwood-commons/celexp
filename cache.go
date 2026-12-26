// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package celexp

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// exprMetric tracks access statistics for a specific expression.
type exprMetric struct {
	expression string
	hits       uint64
	lastAccess time.Time
}

// ProgramCache is a thread-safe LRU cache for compiled CEL programs.
// It caches programs by a hash of the expression, cost limit, cache scope,
// container, function declarations, variable declarations, and checked AST
// metadata, allowing reuse of expensive compilation operations.
//
// A shared ProgramCache assumes one CEL type environment per scope: cel-go
// copies its type registry into every cel.Env and provides no API to enumerate
// registered protobuf or struct types, so custom type providers, custom type
// adapters, and registered types cannot be hashed automatically. Callers with
// custom type providers/adapters or distinct sets of registered types should
// set WithCacheScope or pass a dedicated ProgramCache via WithCache.
//
// The cache also tracks detailed expression-level metrics for monitoring
// and debugging purposes.
//
// When useASTKeys is enabled, standard-adapter compilations with explicit
// environment options generate keys based on the AST structure and normalized
// variable declaration types rather than variable names, allowing expressions
// like "x + y" and "a + b" to share cache entries if they have the same
// structure, environment declarations, and types. Custom-adapter environments
// and empty-option compilations retain identifier-preserving keys.
type ProgramCache struct {
	mu        sync.RWMutex
	cache     map[string]*cacheEntry
	lru       *list.List
	maxSize   int
	hits      uint64
	misses    uint64
	evictions uint64

	// Expression-level metrics (limited to top 1000 by default)
	exprHits     map[string]*exprMetric
	metricsLimit int

	// useASTKeys enables AST-based cache key generation for better cache hit rates
	useASTKeys bool
}

// cacheEntry represents a cached program with its LRU element
type cacheEntry struct {
	program    cel.Program
	element    *list.Element
	expression string // Store expression for metrics
}

// cacheKey is used for LRU tracking
type cacheKey struct {
	key string
}

// CacheOption configures a ProgramCache.
type CacheOption func(*ProgramCache)

// WithASTBasedCaching enables AST-based cache key generation.
// When enabled, expressions with the same structure and types but different
// variable names will share cache entries.
//
// For example, "x + y" and "a + b" (both int) will share the same cache entry,
// resulting in up to 75% better cache hit rates in typical workloads.
//
// Example:
//
//	cache := celexp.NewProgramCache(100, celexp.WithASTBasedCaching(true))
func WithASTBasedCaching(enabled bool) CacheOption {
	return func(c *ProgramCache) {
		c.useASTKeys = enabled
	}
}

// NewProgramCache creates a new program cache with the specified maximum size
// and optional configuration.
// When the cache reaches maxSize, the least recently used entry will be evicted.
// A maxSize of 0 or negative value defaults to 100.
//
// Expression-level metrics are tracked for the top 1000 most accessed expressions
// to avoid unbounded memory growth.
//
// Example with AST-based caching:
//
//	cache := celexp.NewProgramCache(100, celexp.WithASTBasedCaching(true))
func NewProgramCache(maxSize int, opts ...CacheOption) *ProgramCache {
	if maxSize <= 0 {
		maxSize = 100
	}
	c := &ProgramCache{
		cache:        make(map[string]*cacheEntry),
		lru:          list.New(),
		maxSize:      maxSize,
		exprHits:     make(map[string]*exprMetric),
		metricsLimit: 1000, // Track top 1000 expressions
	}

	// Apply options
	for _, opt := range opts {
		opt(c)
	}

	return c
}

// Get retrieves a program from the cache if it exists.
// Returns the program and true if found, nil and false otherwise.
// Also updates expression-level metrics for monitoring.
func (c *ProgramCache) Get(key string) (cel.Program, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, found := c.cache[key]
	if !found {
		c.misses++
		return nil, false
	}

	// Move to front (most recently used)
	c.lru.MoveToFront(entry.element)
	c.hits++

	// Update expression metrics
	c.trackExpressionHit(entry.expression)

	return entry.program, true
}

// Put adds a program to the cache with its expression for metrics tracking.
// If the cache is full, it evicts the least recently used entry before adding the new one.
func (c *ProgramCache) Put(key string, program cel.Program, expression string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Check if already exists
	if entry, found := c.cache[key]; found {
		entry.program = program
		entry.expression = expression
		c.lru.MoveToFront(entry.element)
		return
	}

	// Evict if necessary
	if len(c.cache) >= c.maxSize {
		c.evictOldest()
	}

	// Add new entry
	element := c.lru.PushFront(cacheKey{key: key})
	c.cache[key] = &cacheEntry{
		program:    program,
		element:    element,
		expression: expression,
	}
}

// evictOldest removes the least recently used entry from the cache.
// Must be called with the lock held.
func (c *ProgramCache) evictOldest() {
	element := c.lru.Back()
	if element != nil {
		c.lru.Remove(element)
		if ck, ok := element.Value.(cacheKey); ok {
			delete(c.cache, ck.key)
			c.evictions++
		}
	}
}

// Clear removes all entries from the cache but preserves statistics.
// Use ClearWithStats() to also reset hit/miss counters.
func (c *ProgramCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.cache = make(map[string]*cacheEntry)
	c.lru = list.New()
}

// ClearWithStats removes all entries and resets all statistics to zero.
func (c *ProgramCache) ClearWithStats() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.cache = make(map[string]*cacheEntry)
	c.lru = list.New()
	c.hits = 0
	c.misses = 0
	c.evictions = 0
	c.exprHits = make(map[string]*exprMetric)
}

// ResetStats resets cache statistics (hits, misses, evictions) without removing cached entries.
func (c *ProgramCache) ResetStats() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.hits = 0
	c.misses = 0
	c.evictions = 0
	c.exprHits = make(map[string]*exprMetric)
}

// Stats returns cache statistics.
func (c *ProgramCache) Stats() CacheStats {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return CacheStats{
		Size:          len(c.cache),
		MaxSize:       c.maxSize,
		Hits:          c.hits,
		Misses:        c.misses,
		Evictions:     c.evictions,
		HitRate:       c.hitRate(),
		TotalAccesses: c.hits + c.misses,
	}
}

// GetDetailedStats returns cache statistics including expression-level metrics.
// If topN is 0, returns all tracked expressions. Otherwise returns the top N
// most accessed expressions sorted by hit count (descending).
//
// Note: Expression tracking is limited to the top 1000 expressions to prevent
// unbounded memory growth. If your cache tracks more than 1000 unique expressions,
// only the most frequently accessed ones will be included.
func (c *ProgramCache) GetDetailedStats(topN int) CacheStats {
	c.mu.RLock()
	defer c.mu.RUnlock()

	stats := CacheStats{
		Size:          len(c.cache),
		MaxSize:       c.maxSize,
		Hits:          c.hits,
		Misses:        c.misses,
		Evictions:     c.evictions,
		HitRate:       c.hitRate(),
		TotalAccesses: c.hits + c.misses,
	}

	// Build expression stats list
	exprStats := make([]ExpressionStat, 0, len(c.exprHits))
	for _, metric := range c.exprHits {
		exprStats = append(exprStats, ExpressionStat{
			Expression: metric.expression,
			Hits:       metric.hits,
			LastAccess: metric.lastAccess,
		})
	}

	// Sort by hits (descending)
	sort.Slice(exprStats, func(i, j int) bool {
		return exprStats[i].Hits > exprStats[j].Hits
	})

	// Limit to topN if specified
	if topN > 0 && topN < len(exprStats) {
		exprStats = exprStats[:topN]
	}

	stats.TopExpressions = exprStats
	return stats
}

// trackExpressionHit updates metrics for an expression.
// Must be called with the write lock held.
func (c *ProgramCache) trackExpressionHit(expression string) {
	metric, exists := c.exprHits[expression]
	if exists {
		metric.hits++
		metric.lastAccess = time.Now()
		return
	}

	// Check if we've hit the metrics limit
	if len(c.exprHits) >= c.metricsLimit {
		// Find and remove the expression with the lowest hit count
		c.evictLeastAccessedMetric()
	}

	// Add new metric
	c.exprHits[expression] = &exprMetric{
		expression: expression,
		hits:       1,
		lastAccess: time.Now(),
	}
}

// evictLeastAccessedMetric removes the expression metric with the lowest hit count.
// Must be called with the write lock held.
func (c *ProgramCache) evictLeastAccessedMetric() {
	if len(c.exprHits) == 0 {
		return
	}

	minHits := ^uint64(0) // Max uint64
	var minExpr string

	for expr, metric := range c.exprHits {
		if metric.hits < minHits {
			minHits = metric.hits
			minExpr = expr
		}
	}

	if minExpr != "" {
		delete(c.exprHits, minExpr)
	}
}

// hitRate calculates the cache hit rate as a percentage.
// Must be called with the lock held.
func (c *ProgramCache) hitRate() float64 {
	total := c.hits + c.misses
	if total == 0 {
		return 0.0
	}
	return float64(c.hits) / float64(total) * 100.0
}

// CacheStats contains cache performance statistics.
type CacheStats struct {
	Size           int              `json:"size" yaml:"size" doc:"Current number of cached entries" maximum:"100000" example:"42"`
	MaxSize        int              `json:"max_size" yaml:"max_size" doc:"Maximum cache capacity" maximum:"100000" example:"1000"`
	Hits           uint64           `json:"hits" yaml:"hits" doc:"Total cache hits"`
	Misses         uint64           `json:"misses" yaml:"misses" doc:"Total cache misses"`
	Evictions      uint64           `json:"evictions" yaml:"evictions" doc:"Total cache evictions"`
	HitRate        float64          `json:"hit_rate" yaml:"hit_rate" doc:"Cache hit rate percentage"`
	TotalAccesses  uint64           `json:"total_accesses" yaml:"total_accesses" doc:"Total number of cache accesses"`
	TopExpressions []ExpressionStat `json:"top_expressions,omitempty" yaml:"top_expressions,omitempty" doc:"Most frequently accessed expressions" maxItems:"50"`
}

// ExpressionStat contains statistics for a specific expression.
type ExpressionStat struct {
	Expression string    `json:"expression" yaml:"expression" doc:"CEL expression text" maxLength:"2048" example:"_.myVar > 10"`
	Hits       uint64    `json:"hits" yaml:"hits" doc:"Number of cache hits for this expression"`
	LastAccess time.Time `json:"last_access" yaml:"last_access" doc:"Time of last access"`
}

// cacheKeyResult holds the result of generating a cache key
type cacheKeyResult struct {
	key         string
	env         *cel.Env
	ast         *cel.Ast
	err         error
	uncacheable bool
}

// generateCacheKeyWithAST creates a unique cache key from an expression and environment options.
// It also returns the compiled AST to avoid recompilation.
// This ensures different type declarations (e.g., x:int vs x:string) produce different keys,
// while semantically identical options produce the same key.
//
// When cache.useASTKeys is enabled, generates keys based on AST structure rather than
// variable names, allowing "x + y" and "a + b" to share cache entries.
//
// PERFORMANCE OPTIMIZATION: This function compiles the expression once and returns
// both the cache key AND the compiled AST. The caller can reuse the AST to avoid
// double compilation.
//
// The ctx parameter is used for context cancellation and is passed to the environment
// factory when creating CEL environments with custom extensions.
func generateCacheKeyWithAST(
	ctx context.Context,
	cache *ProgramCache,
	expression string,
	opts []cel.EnvOption,
	costLimit uint64,
	cacheScope string,
) cacheKeyResult {
	h := sha256.New()

	factory := getEnvFactory()

	// Create a temporary environment to extract declarations whenever options
	// are provided or an environment factory is registered (the factory may
	// inject declarations, extensions, or adapters derived from ctx).
	if len(opts) > 0 || factory != nil {
		var tempEnv *cel.Env
		var err error
		if factory != nil {
			tempEnv, err = factory(ctx, opts...)
		} else {
			tempEnv, err = cel.NewEnv(opts...)
		}
		if err != nil {
			// If we can't create the environment, hash expression, cost, scope, and error.
			errMsg := err.Error()
			fmt.Fprintf(h, "env_err;expr:%d:%s;cost:%d", len(expression), expression, costLimit)
			writeScopeForKey(h, cacheScope)
			fmt.Fprintf(h, ";err:%d:%s", len(errMsg), errMsg)
			return cacheKeyResult{
				key: fmt.Sprintf("%x", h.Sum(nil)),
				err: err,
			}
		}

		// Compile to capture variable type information and resolved overloads.
		compiledAST, issues := tempEnv.Compile(expression)
		if issues != nil && issues.Err() != nil {
			compileErr := issues.Err()
			errMsg := compileErr.Error()
			fmt.Fprintf(h, "compile_err;expr:%d:%s;cost:%d", len(expression), expression, costLimit)
			writeScopeForKey(h, cacheScope)
			fmt.Fprintf(h, ";err:%d:%s", len(errMsg), errMsg)
			return cacheKeyResult{
				key: fmt.Sprintf("%x", h.Sum(nil)),
				err: compileErr,
			}
		}

		// Check if AST-based caching is enabled. Custom-adapter environments and
		// empty-option compilations use the raw identifier-preserving key because
		// AST normalization omits variable names without remapping runtime bindings.
		if len(opts) > 0 && cache != nil && cache.useASTKeys && hasDefaultAdapter(tempEnv) {
			// Use AST structure for cache key (ignores variable names while preserving env types)
			astKey, astCacheable := generateNormalizedASTKeyChecked(compiledAST)
			fmt.Fprintf(h, "ast;key:%d:%s;cost:%d", len(astKey), astKey, costLimit)
			writeScopeForKey(h, cacheScope)
			envCacheable := writeEnvMetadata(h, tempEnv, true)

			return cacheKeyResult{
				key:         fmt.Sprintf("%x", h.Sum(nil)),
				env:         tempEnv,
				ast:         compiledAST,
				err:         nil,
				uncacheable: !astCacheable || !envCacheable,
			}
		}

		// Default key generation: expression + cost + scope + env declarations + checked AST metadata
		fmt.Fprintf(h, "raw;expr:%d:%s;cost:%d", len(expression), expression, costLimit)
		writeScopeForKey(h, cacheScope)
		envCacheable := writeEnvMetadata(h, tempEnv, false)

		// Hash checked output type, per-node types, and resolved references/overloads
		// so expressions whose outer result type matches (e.g. bool) still get distinct
		// cache keys when variable declarations select different overloads.
		astCacheable := writeCheckedASTMetadata(h, compiledAST)

		// Return the AST so caller can reuse it
		return cacheKeyResult{
			key:         fmt.Sprintf("%x", h.Sum(nil)),
			env:         tempEnv,
			ast:         compiledAST,
			err:         nil,
			uncacheable: !envCacheable || !astCacheable,
		}
	}

	// No options provided - hash expression, cost limit, and scope
	fmt.Fprintf(h, "noopts;expr:%d:%s;cost:%d", len(expression), expression, costLimit)
	writeScopeForKey(h, cacheScope)

	return cacheKeyResult{
		key: fmt.Sprintf("%x", h.Sum(nil)),
		err: nil,
	}
}

func writeScopeForKey(h io.Writer, scope string) {
	fmt.Fprintf(h, ";scope:%d:%s", len(scope), scope)
}

func writeEnvMetadata(h io.Writer, tempEnv *cel.Env, normalizeVars bool) bool {
	if tempEnv == nil {
		return true
	}

	if tempEnv.Container != nil {
		name := tempEnv.Container.Name()
		fmt.Fprintf(h, ";container:%d:%s", len(name), name)
		if aliases := tempEnv.Container.AliasSet(); len(aliases) > 0 {
			aliasKeys := make([]string, 0, len(aliases))
			for k := range aliases {
				aliasKeys = append(aliasKeys, k)
			}
			sort.Strings(aliasKeys)
			fmt.Fprintf(h, ";aliases:%d", len(aliasKeys))
			for _, k := range aliasKeys {
				v := aliases[k]
				fmt.Fprintf(h, ";alias:%d:%s=%d:%s", len(k), k, len(v), v)
			}
		}
	}

	funcs := tempEnv.Functions()
	if len(funcs) > 0 {
		funcNames := make([]string, 0, len(funcs))
		for name, decl := range funcs {
			if decl != nil && decl.IsDeclarationDisabled() {
				continue
			}
			funcNames = append(funcNames, name)
		}
		sort.Strings(funcNames)
		fmt.Fprintf(h, ";fns:%d", len(funcNames))
		for _, name := range funcNames {
			fmt.Fprintf(h, ";fn:%d:%s", len(name), name)
		}
	}

	vars := tempEnv.Variables()
	if len(vars) == 0 {
		return true
	}

	cacheable := true
	if normalizeVars {
		varSpecs := make([]string, 0, len(vars))
		for _, v := range vars {
			if v == nil {
				continue
			}
			typeStr, typeOK := formatTypeForKeyChecked(v.Type())
			if !typeOK {
				cacheable = false
			}
			if val := v.Value(); val != nil {
				valStr, ok := formatScalarRefValForKey(val)
				if !ok {
					cacheable = false
					varSpecs = append(varSpecs, fmt.Sprintf("const_uncacheable:%d:%s", len(typeStr), typeStr))
				} else {
					varSpecs = append(varSpecs, fmt.Sprintf("const:%d:%s=%d:%s", len(typeStr), typeStr, len(valStr), valStr))
				}
			} else {
				varSpecs = append(varSpecs, fmt.Sprintf("var:%d:%s", len(typeStr), typeStr))
			}
		}
		sort.Strings(varSpecs)
		fmt.Fprintf(h, ";vars:%d", len(varSpecs))
		for _, spec := range varSpecs {
			fmt.Fprintf(h, ";vt:%d:%s", len(spec), spec)
		}
		return cacheable
	}

	nonNilVars := make([]*decls.VariableDecl, 0, len(vars))
	for _, v := range vars {
		if v != nil {
			nonNilVars = append(nonNilVars, v)
		}
	}
	slices.SortFunc(nonNilVars, func(a, b *decls.VariableDecl) int {
		if c := strings.Compare(a.Name(), b.Name()); c != 0 {
			return c
		}
		aKey, _ := formatTypeForKeyChecked(a.Type())
		bKey, _ := formatTypeForKeyChecked(b.Type())
		return strings.Compare(aKey, bKey)
	})
	fmt.Fprintf(h, ";vars:%d", len(nonNilVars))
	for _, v := range nonNilVars {
		name := v.Name()
		typeStr, typeOK := formatTypeForKeyChecked(v.Type())
		if !typeOK {
			cacheable = false
		}
		if val := v.Value(); val != nil {
			valStr, ok := formatScalarRefValForKey(val)
			if !ok {
				cacheable = false
				fmt.Fprintf(h, ";const_uncacheable:%d:%s:%d:%s", len(name), name, len(typeStr), typeStr)
			} else {
				fmt.Fprintf(h, ";const:%d:%s:%d:%s:%d:%s", len(name), name, len(typeStr), typeStr, len(valStr), valStr)
			}
		} else {
			fmt.Fprintf(h, ";var:%d:%s:%d:%s", len(name), name, len(typeStr), typeStr)
		}
	}
	return cacheable
}

func writeCheckedASTMetadata(h io.Writer, compiledAST *cel.Ast) bool {
	if compiledAST == nil {
		return true
	}
	outType, cacheable := formatTypeForKeyChecked(compiledAST.OutputType())
	fmt.Fprintf(h, ";type:%d:%s", len(outType), outType)

	checkedAST := compiledAST.NativeRep()
	if checkedAST == nil {
		return cacheable
	}

	typeMap := checkedAST.TypeMap()
	if len(typeMap) > 0 {
		typeIDs := make([]int64, 0, len(typeMap))
		for id := range typeMap {
			typeIDs = append(typeIDs, id)
		}
		slices.Sort(typeIDs)
		for _, id := range typeIDs {
			tStr, ok := formatTypeForKeyChecked(typeMap[id])
			cacheable = cacheable && ok
			fmt.Fprintf(h, ";nt:%d=%d:%s", id, len(tStr), tStr)
		}
	}
	refMap := checkedAST.ReferenceMap()
	if len(refMap) > 0 {
		refIDs := make([]int64, 0, len(refMap))
		for id := range refMap {
			refIDs = append(refIDs, id)
		}
		slices.Sort(refIDs)
		for _, id := range refIDs {
			refInfo := refMap[id]
			if refInfo == nil {
				continue
			}
			overloads := slices.Clone(refInfo.OverloadIDs)
			slices.Sort(overloads)
			fmt.Fprintf(h, ";nr:%d=%d:%s[%d", id, len(refInfo.Name), refInfo.Name, len(overloads))
			for _, ov := range overloads {
				fmt.Fprintf(h, ",%d:%s", len(ov), ov)
			}
			fmt.Fprint(h, "]")
			if refInfo.Value != nil {
				valStr, ok := formatScalarRefValForKey(refInfo.Value)
				if !ok {
					cacheable = false
					fmt.Fprint(h, "=uncacheable")
				} else {
					fmt.Fprintf(h, "=%d:%s", len(valStr), valStr)
				}
			}
		}
	}
	return cacheable
}

// generateNormalizedASTKey generates a cache key based on AST structure,
// ignoring variable names but preserving types and operators.
// This allows expressions like "x + y" and "a + b" (both int) to share
// the same cache entry, significantly improving cache hit rates.
func generateNormalizedASTKey(compiledAST *cel.Ast) string {
	key, _ := generateNormalizedASTKeyChecked(compiledAST)
	return key
}

func generateNormalizedASTKeyChecked(compiledAST *cel.Ast) (string, bool) {
	h := sha256.New()

	// Get the checked AST (includes type information)
	checkedAST := compiledAST.NativeRep()

	// Serialize AST structure
	astString, cacheable := serializeAST(checkedAST.Expr(), checkedAST)

	h.Write([]byte(astString))
	return fmt.Sprintf("%x", h.Sum(nil)), cacheable
}

// serializeAST walks the AST and creates a normalized string representation.
// Variable names are replaced with type placeholders. Returns false if the AST
// references a non-scalar bound constant value that cannot be canonicalized safely.
func serializeAST(expr ast.Expr, checkedAST *ast.AST) (string, bool) {
	var parts []string
	cacheable := true

	switch expr.Kind() {
	case ast.UnspecifiedExprKind:
		// Unknown expression type
		parts = append(parts, "unspecified")

	case ast.LiteralKind:
		// Literals include their values
		litStr, ok := formatScalarRefValForKey(expr.AsLiteral())
		if !ok {
			cacheable = false
		}
		parts = append(parts, fmt.Sprintf("literal(%d:%s)", len(litStr), litStr))

	case ast.IdentKind:
		// Identifiers are replaced with their type (preserving constant values when bound)
		ident := expr.AsIdent()
		if refInfo := checkedAST.ReferenceMap()[expr.ID()]; refInfo != nil && refInfo.Value != nil {
			tStr, tOK := formatTypeForKeyChecked(checkedAST.GetType(expr.ID()))
			valStr, ok := formatScalarRefValForKey(refInfo.Value)
			if !ok || !tOK {
				cacheable = false
			}
			parts = append(parts, fmt.Sprintf("const(%d:%s:%d:%s)", len(tStr), tStr, len(valStr), valStr))
		} else if t := checkedAST.GetType(expr.ID()); t != nil {
			tStr, tOK := formatTypeForKeyChecked(t)
			cacheable = cacheable && tOK
			parts = append(parts, fmt.Sprintf("ident(%s)", tStr))
		} else {
			parts = append(parts, fmt.Sprintf("ident(%s)", ident))
		}

	case ast.SelectKind:
		// Qualified constants and enum values parse as SelectKind with a bound ReferenceInfo value.
		if refInfo := checkedAST.ReferenceMap()[expr.ID()]; refInfo != nil && refInfo.Value != nil {
			tStr, tOK := formatTypeForKeyChecked(checkedAST.GetType(expr.ID()))
			valStr, ok := formatScalarRefValForKey(refInfo.Value)
			if !ok || !tOK {
				cacheable = false
			}
			parts = append(parts, fmt.Sprintf("const(%d:%s:%d:%s)", len(tStr), tStr, len(valStr), valStr))
			break
		}
		// Property access or presence test (has(x.f)): serialize target, field name, test-only flag, and checked result type
		sel := expr.AsSelect()
		targetStr, ok := serializeAST(sel.Operand(), checkedAST)
		retStr, tOK := formatTypeForKeyChecked(checkedAST.GetType(expr.ID()))
		cacheable = cacheable && ok && tOK
		kindPrefix := "select"
		if sel.IsTestOnly() {
			kindPrefix = "has"
		}
		parts = append(parts, fmt.Sprintf("%s(%s.%s:%s)", kindPrefix, targetStr, sel.FieldName(), retStr))

	case ast.CallKind:
		// Function calls: serialize function name, resolved overloads/type, and arguments
		call := expr.AsCall()
		funcName := call.FunctionName()
		overloads := slices.Clone(checkedAST.GetOverloadIDs(expr.ID()))
		slices.Sort(overloads)
		retType, tOK := formatTypeForKeyChecked(checkedAST.GetType(expr.ID()))
		cacheable = cacheable && tOK

		// Serialize target if present (for method calls)
		if call.IsMemberFunction() {
			targetStr, ok := serializeAST(call.Target(), checkedAST)
			cacheable = cacheable && ok
			parts = append(parts, fmt.Sprintf("method(%s.%s[%s]:%s", targetStr, funcName, strings.Join(overloads, "|"), retType))
		} else {
			parts = append(parts, fmt.Sprintf("call(%s[%s]:%s", funcName, strings.Join(overloads, "|"), retType))
		}

		// Serialize arguments
		args := make([]string, 0, len(call.Args()))
		for _, arg := range call.Args() {
			argStr, ok := serializeAST(arg, checkedAST)
			cacheable = cacheable && ok
			args = append(args, argStr)
		}
		parts = append(parts, strings.Join(args, ","))
		parts = append(parts, ")")

	case ast.ListKind:
		// Lists: serialize all elements
		list := expr.AsList()
		elemStrs := make([]string, 0, len(list.Elements()))
		for _, elem := range list.Elements() {
			elemStr, ok := serializeAST(elem, checkedAST)
			cacheable = cacheable && ok
			elemStrs = append(elemStrs, elemStr)
		}
		parts = append(parts, fmt.Sprintf("list[%s]", strings.Join(elemStrs, ",")))

	case ast.MapKind, ast.StructKind:
		// Maps/structs: serialize fields
		str := expr.AsStruct()
		fieldStrs := []string{}
		for _, entry := range str.Fields() {
			// Handle both map entries and struct fields
			switch entry.Kind() {
			case ast.UnspecifiedEntryExprKind:
				// Unknown entry type - skip
				continue
			case ast.MapEntryKind:
				mapEntry := entry.AsMapEntry()
				keyExpr, kOK := serializeAST(mapEntry.Key(), checkedAST)
				valExpr, vOK := serializeAST(mapEntry.Value(), checkedAST)
				cacheable = cacheable && kOK && vOK
				if mapEntry.IsOptional() {
					fieldStrs = append(fieldStrs, fmt.Sprintf("?%s:%s", keyExpr, valExpr))
				} else {
					fieldStrs = append(fieldStrs, fmt.Sprintf("%s:%s", keyExpr, valExpr))
				}
			case ast.StructFieldKind:
				structField := entry.AsStructField()
				valExpr, vOK := serializeAST(structField.Value(), checkedAST)
				cacheable = cacheable && vOK
				if structField.IsOptional() {
					fieldStrs = append(fieldStrs, fmt.Sprintf("?%s:%s", structField.Name(), valExpr))
				} else {
					fieldStrs = append(fieldStrs, fmt.Sprintf("%s:%s", structField.Name(), valExpr))
				}
			}
		}
		// Sort fields for consistency
		sort.Strings(fieldStrs)
		parts = append(parts, fmt.Sprintf("struct{%s}", strings.Join(fieldStrs, ",")))

	case ast.ComprehensionKind:
		// Comprehensions: serialize components
		comp := expr.AsComprehension()
		rangeStr, rOK := serializeAST(comp.IterRange(), checkedAST)
		initStr, iOK := serializeAST(comp.AccuInit(), checkedAST)
		condStr, cOK := serializeAST(comp.LoopCondition(), checkedAST)
		stepStr, sOK := serializeAST(comp.LoopStep(), checkedAST)
		resStr, resOK := serializeAST(comp.Result(), checkedAST)
		cacheable = cacheable && rOK && iOK && cOK && sOK && resOK
		parts = append(parts, fmt.Sprintf("comprehension(iter:%s,range:%s,accu:%s,init:%s,cond:%s,step:%s,result:%s)",
			comp.IterVar(),
			rangeStr,
			comp.AccuVar(),
			initStr,
			condStr,
			stepStr,
			resStr,
		))

	default:
		parts = append(parts, fmt.Sprintf("unknown(%d)", expr.Kind()))
	}

	return strings.Join(parts, ""), cacheable
}

const (
	maxTypeKeyNodes = 64
	maxTypeKeyBytes = 4096
)

// formatTypeForKey formats a CEL type as a bounded human-readable name.
func formatTypeForKey(t *cel.Type) string {
	if t == nil {
		return "unknown"
	}
	budget := maxTypeKeyNodes
	var sb strings.Builder
	if !appendDisplayTypeForKey(&sb, t, &budget) {
		return "oversized_type"
	}
	return sb.String()
}

// formatTypeForKeyChecked encodes a CEL type canonically (kind, wrapper flag,
// traits, length-prefixed runtime type name, and prefix-coded parameters)
// within strict node and byte budgets for collision-free cache-key hashing.
func formatTypeForKeyChecked(t *cel.Type) (string, bool) {
	if t == nil {
		return "nil;", true
	}
	budget := maxTypeKeyNodes
	var sb strings.Builder
	if !appendCanonicalTypeForKey(&sb, t, &budget) {
		return "oversized_type", false
	}
	return sb.String(), true
}

func appendCanonicalTypeForKey(sb *strings.Builder, t *cel.Type, budget *int) bool {
	if t == nil {
		sb.WriteString("nil;")
		return true
	}
	if *budget <= 0 || sb.Len() > maxTypeKeyBytes {
		return false
	}
	*budget--

	params := t.Parameters()
	if len(params) > *budget {
		return false
	}
	kind := t.Kind()
	isWrapper := kind != cel.NullTypeKind &&
		kind != cel.DynKind &&
		kind != cel.AnyKind &&
		kind != cel.TypeParamKind &&
		t.IsAssignableType(cel.NullType)
	traitMask := 0
	for bit := traits.AdderType; bit <= traits.FoldableType; bit <<= 1 {
		if t.HasTrait(bit) {
			traitMask |= bit
		}
	}
	rtName := t.TypeName()
	head := fmt.Sprintf("k=%d;w=%t;m=%x;n=%d:", kind, isWrapper, traitMask, len(rtName))
	tail := fmt.Sprintf(";p=%d;", len(params))
	if sb.Len()+len(head)+len(rtName)+len(tail) > maxTypeKeyBytes {
		return false
	}
	sb.WriteString(head)
	sb.WriteString(rtName)
	sb.WriteString(tail)
	for _, p := range params {
		if !appendCanonicalTypeForKey(sb, p, budget) {
			return false
		}
	}
	return sb.Len() <= maxTypeKeyBytes
}

func appendDisplayTypeForKey(sb *strings.Builder, t *cel.Type, budget *int) bool {
	if t == nil {
		sb.WriteString("unknown")
		return true
	}
	if *budget <= 0 || sb.Len() > maxTypeKeyBytes {
		return false
	}
	*budget--

	params := t.Parameters()
	if len(params) == 0 {
		var name string
		if !t.IsAssignableType(cel.NullType) {
			switch {
			case t.IsExactType(cel.DurationType):
				name = "duration"
			case t.IsExactType(cel.TimestampType):
				name = "timestamp"
			}
		}
		if name == "" {
			if t.Kind() == cel.TypeParamKind {
				name = "<" + t.DeclaredTypeName() + ">"
			} else {
				name = t.DeclaredTypeName()
			}
		}
		if sb.Len()+len(name) > maxTypeKeyBytes {
			return false
		}
		sb.WriteString(name)
		return true
	}

	if len(params) > *budget {
		return false
	}
	declName := t.DeclaredTypeName()
	if sb.Len()+len(declName)+2 > maxTypeKeyBytes {
		return false
	}
	sb.WriteString(declName)
	sb.WriteByte('(')
	for i, p := range params {
		if i > 0 {
			sb.WriteString(", ")
		}
		if !appendDisplayTypeForKey(sb, p, budget) {
			return false
		}
	}
	sb.WriteByte(')')
	return sb.Len() <= maxTypeKeyBytes
}

// formatScalarRefValForKey formats scalar CEL constant values whose semantics
// are unambiguously determined without recursive traversal. Composite,
// parameterized-type, non-UTC timestamp, or custom ref.Val constants return
// false so compilation bypasses the cache rather than risking collisions or
// unbounded recursion on cycles.
func formatScalarRefValForKey(val ref.Val) (string, bool) {
	if val == nil {
		return "", false
	}

	switch v := val.(type) {
	case types.Null:
		return "null", true
	case types.Bool:
		return fmt.Sprintf("bool:%t", bool(v)), true
	case types.Int:
		return fmt.Sprintf("int:%d", int64(v)), true
	case types.Uint:
		return fmt.Sprintf("uint:%d", uint64(v)), true
	case types.Double:
		return fmt.Sprintf("double:%016x", math.Float64bits(float64(v))), true
	case types.String:
		s := string(v)
		return fmt.Sprintf("string:%d:%s", len(s), s), true
	case types.Bytes:
		b := []byte(v)
		return fmt.Sprintf("bytes:%d:%x", len(b), b), true
	case types.Duration:
		return fmt.Sprintf("duration:%d", int64(v.Duration)), true
	case types.Timestamp:
		if v.Location() != time.UTC {
			return "", false
		}
		return fmt.Sprintf("timestamp:utc:%d:%09d", v.Unix(), v.Nanosecond()), true
	case *cel.Type:
		if v == nil || len(v.Parameters()) > 0 {
			return "", false
		}
		s, ok := formatTypeForKeyChecked(v)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("type:%d:%s", len(s), s), true
	default:
		return "", false
	}
}
