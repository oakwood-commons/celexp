// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package celexp

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"github.com/oakwood-commons/celexp/conversion"
)

// Library-owned defaults (SEAM 3). These were previously sourced from scafctl's
// settings package; the library owns them so it is self-contained. An embedder
// may override DefaultCacheSize directly or via SetDefaultCostLimit.
const (
	// DefaultCacheSizeConst is the default size for the CEL program cache.
	DefaultCacheSizeConst = 10000
	// DefaultCostLimitConst is the default cost limit for CEL expression
	// evaluation (0 disables cost limiting).
	DefaultCostLimitConst uint64 = 1000000
)

var (
	// defaultCache is the package-level cache used by Expression.Compile()
	defaultCache     *ProgramCache
	defaultCacheOnce sync.Once
	defaultCacheMu   sync.RWMutex // Protects cache replacement for testing

	// DefaultCacheSize is the default size for the package-level cache
	// Aligned with global cache size for consistency. Mutable via
	// SetDefaultCacheSize; seeded from DefaultCacheSizeConst.
	DefaultCacheSize = DefaultCacheSizeConst

	// defaultCostLimit is the default cost limit for CEL expression evaluation
	// Set to 0 to disable cost limiting
	// Use GetDefaultCostLimit() and SetDefaultCostLimit() for thread-safe access
	defaultCostLimit atomic.Uint64

	// envFactory is a function that creates CEL environments with all extensions loaded.
	// This is set by the env package to avoid circular dependencies.
	// If nil, cel.NewEnv() is used as fallback (without custom extensions).
	envFactory            func(context.Context, ...cel.EnvOption) (*cel.Env, error)
	envFactoryInitialized bool
	envFactoryMu          sync.RWMutex

	// cacheFactory is a function that returns the global program cache.
	// This is set by the env package to avoid circular dependencies.
	// If nil, GetDefaultCache() creates a local cache.
	cacheFactory            func() *ProgramCache
	cacheFactoryInitialized bool
	cacheFactoryMu          sync.RWMutex
)

// init initializes the default cost limit
//
//nolint:gochecknoinits // Required to initialize atomic.Uint64 default value
func init() {
	defaultCostLimit.Store(DefaultCostLimitConst)
}

// GetDefaultCostLimit returns the current default cost limit.
// This is thread-safe.
func GetDefaultCostLimit() uint64 {
	return defaultCostLimit.Load()
}

// SetDefaultCostLimit sets the default cost limit for all subsequent compilations
// that don't specify an explicit cost limit.
// This is thread-safe and can be called at runtime.
//
// Example:
//
//	celexp.SetDefaultCostLimit(500000)  // Lower limit for security
//	celexp.SetDefaultCostLimit(0)       // Disable cost limiting
func SetDefaultCostLimit(limit uint64) {
	defaultCostLimit.Store(limit)
}

// SetEnvFactory sets the factory function used to create CEL environments.
// This should be called once during application initialization by the env package.
// It allows celexp to use environments with all custom extensions without circular dependencies.
//
// This function is thread-safe: it is guarded by a mutex and an initialized flag
// so only the first call takes effect.
func SetEnvFactory(factory func(context.Context, ...cel.EnvOption) (*cel.Env, error)) {
	envFactoryMu.Lock()
	defer envFactoryMu.Unlock()
	if !envFactoryInitialized {
		envFactory = factory
		envFactoryInitialized = true
	}
}

// getEnvFactory returns the current environment factory function.
// If no factory has been set, returns nil and the caller should use cel.NewEnv() as fallback.
func getEnvFactory() func(context.Context, ...cel.EnvOption) (*cel.Env, error) {
	envFactoryMu.RLock()
	defer envFactoryMu.RUnlock()
	return envFactory
}

// SetCacheFactory sets the factory function used to get the global program cache.
// This should be called once during application initialization by the env package.
// It allows celexp to use the global cache without circular dependencies.
//
// This function is thread-safe: it is guarded by a mutex and an initialized flag
// so only the first call takes effect.
//
// Example (called by env package during initialization):
//
//	celexp.SetCacheFactory(env.GlobalCache)
func SetCacheFactory(factory func() *ProgramCache) {
	cacheFactoryMu.Lock()
	defer cacheFactoryMu.Unlock()
	if !cacheFactoryInitialized {
		cacheFactory = factory
		cacheFactoryInitialized = true
	}
}

// getCacheFactory returns the current cache factory function.
// If no factory has been set, returns nil and the caller should use GetDefaultCache().
func getCacheFactory() func() *ProgramCache {
	cacheFactoryMu.RLock()
	defer cacheFactoryMu.RUnlock()
	return cacheFactory
}

type (
	Expression      string
	ExtFunctionList []ExtFunction
)

// VarInfo describes a declared variable with its name and type information.
// This is useful for debugging, documentation generation, and validation.
type VarInfo struct {
	// Name is the variable name as it appears in expressions
	Name string `json:"name" yaml:"name" doc:"Variable name as it appears in expressions" maxLength:"256" example:"myVar"`

	// Type is a human-readable type name (e.g., "int", "string", "list", "map")
	Type string `json:"type" yaml:"type" doc:"Human-readable type name" maxLength:"64" example:"string"`

	// CelType is the underlying CEL type object for advanced type checking
	CelType *cel.Type `json:"-" yaml:"-" doc:"Underlying CEL type object for advanced type checking"`
}

// ExtFunction defines a custom CEL extension function that can be registered
// with the CEL environment to extend the expression language capabilities.
type ExtFunction struct {
	Name      string `json:"name,omitempty" yaml:"name,omitempty" doc:"Function name" maxLength:"128" example:"size"`
	Signature string `json:"signature,omitempty" yaml:"signature,omitempty" doc:"Type signature" maxLength:"256" example:"map.add(map<string,dyn>, string, dyn) -> map<string,dyn>"`
	Category  string `json:"category,omitempty" yaml:"category,omitempty" doc:"Function category" maxLength:"64" example:"collections"`
	// Namespace is the allowlist unit used by ext.Select/env.NewRestricted to
	// build least-privilege CEL environments. It is assigned explicitly per
	// entry (never derived from Name) because Name is not a uniform namespace:
	// BuiltIn() entries name a cel-go extension/option (e.g. "strings",
	// "optionalTypes"), while Custom() entries name a fully-qualified function
	// (e.g. "regex.match"). Explicit assignment also resolves the deliberate
	// overlap where celexp's "strings.*" custom functions and cel-go's built-in
	// "strings" extension both belong to the same "strings" namespace.
	Namespace     string          `json:"namespace,omitempty" yaml:"namespace,omitempty" doc:"Allowlist unit for restricted/least-privilege environments" maxLength:"64" example:"strings"`
	Links         []string        `json:"links,omitempty" yaml:"links,omitempty" doc:"Reference URLs" maxItems:"10"`
	Examples      []Example       `json:"examples,omitempty" yaml:"examples,omitempty" doc:"Usage examples" maxItems:"20"`
	Description   string          `json:"description,omitempty" yaml:"description,omitempty" doc:"Human-readable description" maxLength:"1024" example:"Returns the size of a collection"`
	EnvOptions    []cel.EnvOption `json:"-" yaml:"-" doc:"CEL environment options"`
	FunctionNames []string        `json:"function_names,omitempty" yaml:"function_names,omitempty" doc:"CEL function names registered" maxItems:"10"`
	Custom        bool            `json:"custom,omitempty" yaml:"custom,omitempty" doc:"Whether this is a scafctl-specific function"`
}

// GetName returns the function name, implementing the named interface
// for use with generic filter helpers.
func (f ExtFunction) GetName() string {
	return f.Name
}

// GetDescription returns the function description for search filtering.
func (f ExtFunction) GetDescription() string {
	return f.Description
}

// GetSubNames returns individual function names within this group
// (e.g., "base64.encode", "base64.decode" for the "encoders" group).
func (f ExtFunction) GetSubNames() []string {
	return f.FunctionNames
}

// Example represents a usage example for a CEL extension function,
// including the expression to evaluate and the expected result.
type Example struct {
	Description string   `json:"description,omitempty" yaml:"description,omitempty" doc:"What the example demonstrates" maxLength:"512" example:"Check if a list is empty"`
	Expression  string   `json:"expression,omitempty" yaml:"expression,omitempty" doc:"CEL expression snippet" maxLength:"2048" example:"size(myList) == 0"`
	Links       []string `json:"links,omitempty" yaml:"links,omitempty" doc:"Reference URLs for the example" maxItems:"10"`
}

// Option is a functional option for configuring expression compilation.
// Use With* functions to create options.
type Option func(*compileConfig)

// compileConfig holds the configuration for expression compilation.
type compileConfig struct {
	ctx        context.Context
	cache      *ProgramCache
	costLimit  *uint64
	cacheScope string
}

// WithContext sets the context for compilation, enabling cancellation and timeouts.
//
// Example:
//
//	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
//	defer cancel()
//	expr.Compile([]cel.EnvOption{cel.Variable("x", cel.IntType)}, WithContext(ctx))
func WithContext(ctx context.Context) Option {
	return func(c *compileConfig) {
		c.ctx = ctx
		// Propagate context-level cost limit so that callers using
		// WithContext alone (e.g. provider input resolution) honour
		// the solution-level limit without an explicit WithCostLimit.
		if limit, ok := CostLimitFromContext(ctx); ok && limit > 0 {
			c.costLimit = &limit
		}
	}
}

// WithCache sets a custom cache instance for compiled programs.
// If not specified, uses the default package-level cache (or the cache
// registered via SetCacheFactory).
//
// A shared ProgramCache assumes one CEL type environment per scope. Callers
// with custom type providers, custom type adapters, or distinct sets of
// registered protobuf or struct types should set WithCacheScope or pass a
// dedicated ProgramCache via WithCache.
//
// Example:
//
//	myCache := celexp.NewProgramCache(500)
//	expr.Compile([]cel.EnvOption{cel.Variable("x", cel.IntType)}, WithCache(myCache))
func WithCache(cache *ProgramCache) Option {
	return func(c *compileConfig) {
		c.cache = cache
	}
}

// WithCacheScope sets a caller-defined scope identifier that is hashed into
// the ProgramCache key to isolate distinct CEL type environments sharing a
// cache.
//
// Because cel-go copies its type registry into each cel.Env and exposes no API
// to enumerate registered types, custom type providers, custom type adapters,
// and registered protobuf or struct types cannot be hashed automatically.
// Unscoped compilations (empty scope) share the default scope for standard
// registry environments and bypass the cache when a custom type adapter is
// installed. Providing a non-empty scope partitions the cache key and enables
// caching (storing and restoring the environment's type adapter alongside the
// compiled program) for custom adapters, custom registries, and registered
// types.
//
// A shared ProgramCache assumes one CEL type environment per scope: all
// compilations using the same scope string within a cache must use compatible
// type providers, adapters, and registered types.
//
// Example:
//
//	expr.Compile(envOpts, WithCacheScope("proto-v1"))
func WithCacheScope(scope string) Option {
	return func(c *compileConfig) {
		c.cacheScope = scope
	}
}

// WithCostLimit sets a custom cost limit for expression evaluation.
// The cost limit prevents expensive expressions from consuming excessive resources.
// If not specified, uses the default cost limit (see GetDefaultCostLimit).
//
// Example:
//
//	expr.Compile([]cel.EnvOption{cel.Variable("x", cel.IntType)}, WithCostLimit(50000))
func WithCostLimit(limit uint64) Option {
	return func(c *compileConfig) {
		c.costLimit = &limit
	}
}

// WithNoCostLimit disables cost limiting for the expression.
// Use with caution as this allows expressions to consume unlimited resources.
//
// Example:
//
//	expr.Compile([]cel.EnvOption{cel.Variable("x", cel.IntType)}, WithNoCostLimit())
func WithNoCostLimit() Option {
	return func(c *compileConfig) {
		zero := uint64(0)
		c.costLimit = &zero
	}
}

// GetDefaultCache returns the package-level cache instance used by Expression.Compile().
// The cache is lazily initialized on first access with DefaultCacheSize entries (10,000).
// All calls return the same cache instance (singleton pattern).
//
// Use this when you need to access cache statistics:
//
//	stats := celexp.GetDefaultCache().Stats()
//	fmt.Printf("Cache hit rate: %.1f%%\n", stats.HitRate)
func GetDefaultCache() *ProgramCache {
	defaultCacheMu.RLock()
	defer defaultCacheMu.RUnlock()

	defaultCacheOnce.Do(func() {
		defaultCache = NewProgramCache(DefaultCacheSize)
	})
	return defaultCache
}

// ResetDefaultCache clears and recreates the default cache.
// This is intended for testing only - use explicit caches in production.
//
// WARNING: This is not thread-safe with respect to ongoing compilations.
// Only call this from test setup functions, not from production code or
// concurrent tests.
//
// Example:
//
//	func TestMyFeature(t *testing.T) {
//	    celexp.ResetDefaultCache() // Clean slate for this test
//	    // ... test code ...
//	}
func ResetDefaultCache() {
	defaultCacheMu.Lock()
	defer defaultCacheMu.Unlock()

	// Create a new cache, replacing the old one
	defaultCache = NewProgramCache(DefaultCacheSize)

	// Note: We cannot reset sync.Once, so the cache initialization
	// will be considered "done" even after reset. This is acceptable
	// for testing purposes since we're replacing the cache directly.
}

// SetDefaultCacheSize sets the size of the default cache.
// This must be called before the first call to GetDefaultCache() or Expression.Compile().
// Once the cache is initialized, this function has no effect.
func SetDefaultCacheSize(size int) {
	DefaultCacheSize = size
}

// GetDefaultCacheStats returns statistics for the default cache.
// This is a convenience wrapper around GetDefaultCache().Stats().
//
// Example:
//
//	stats := celexp.GetDefaultCacheStats()
//	fmt.Printf("Cache: %d/%d entries, %.1f%% hit rate\n",
//		stats.Size, stats.MaxSize, stats.HitRate)
func GetDefaultCacheStats() CacheStats {
	return GetDefaultCache().Stats()
}

// ClearDefaultCache clears all entries from the default cache.
// This is useful for testing or when you want to free memory.
// Note: This does not reset the cache size or the sync.Once initialization.
func ClearDefaultCache() {
	GetDefaultCache().Clear()
}

// adaptedProgram is a cached program paired with the type adapter of the
// environment that built it.
type adaptedProgram struct {
	cel.Program
	adapter types.Adapter
}

// CompileResult contains the compiled CEL program and metadata
type CompileResult struct {
	// Program is the compiled CEL program ready for evaluation
	Program cel.Program

	// Expression is the original expression that was compiled
	Expression Expression

	// costLimit is the cost limit applied during compilation.
	// Used to enrich error messages when cost is exceeded.
	costLimit uint64

	// declaredVars maps variable names to their declared CEL types.
	// This is populated during compilation and used for runtime type validation.
	// Use ValidateVars() to check if evaluation variables match these declarations.
	declaredVars map[string]*cel.Type

	// envOpts stores the environment options used during compilation.
	// This enables variable type extraction and validation.
	envOpts []cel.EnvOption

	// adapter is the compile environment's type adapter, used to adapt
	// values resolved lazily from a LazyMap. Nil means the default adapter.
	adapter types.Adapter
}

// Compile parses, checks, and compiles a CEL expression into an executable program.
//
// This is the primary compilation method with a clean, flexible API.
// CEL environment options (variables, functions) are specified first,
// followed by optional configuration using With* functions.
//
// FEATURES:
//   - Uses package-level default cache automatically (lazy-initialized, DefaultCacheSize entries)
//   - Default cost limit of 1,000,000 to prevent DoS attacks (configurable via SetDefaultCostLimit)
//   - Thread-safe and optimized for repeated compilations
//   - Supports context cancellation, custom cache, cache scopes, and cost limits via options
//
// CACHE ISOLATION:
// A shared ProgramCache assumes one CEL type environment per scope. Variable
// declarations, function names, and container settings are hashed into the
// cache key automatically, whereas custom type providers, custom type
// adapters, and registered protobuf or struct types cannot be introspected from
// cel.Env. Callers with custom providers/adapters or distinct sets of
// registered types should pass WithCacheScope to partition a shared cache or
// WithCache with a dedicated ProgramCache.
//
// Examples:
//
// Simple usage:
//
//	expr := celexp.Expression("x + y")
//	result, err := expr.Compile([]cel.EnvOption{
//	    cel.Variable("x", cel.IntType),
//	    cel.Variable("y", cel.IntType),
//	})
//
// With context and custom cost limit:
//
//	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
//	defer cancel()
//	result, err := expr.Compile(
//	    []cel.EnvOption{cel.Variable("x", cel.IntType)},
//	    WithContext(ctx),
//	    WithCostLimit(50000),
//	)
//
// With custom cache:
//
//	myCache := celexp.NewProgramCache(500)
//	result, err := expr.Compile(
//	    []cel.EnvOption{cel.Variable("x", cel.IntType)},
//	    WithCache(myCache),
//	)
func (e Expression) Compile(envOpts []cel.EnvOption, opts ...Option) (*CompileResult, error) {
	// Build configuration from options
	config := &compileConfig{
		ctx: context.Background(),
	}
	for _, opt := range opts {
		opt(config)
	}

	// Set defaults
	if config.cache == nil {
		// Try to use global cache factory first, fall back to local default cache
		if factory := getCacheFactory(); factory != nil {
			config.cache = factory()
		} else {
			config.cache = GetDefaultCache()
		}
	}
	if config.costLimit == nil {
		defaultLimit := GetDefaultCostLimit()
		config.costLimit = &defaultLimit
	}

	// Check context before starting
	if err := config.ctx.Err(); err != nil {
		return nil, err
	}

	// Generate cache key WITH compiled AST - this avoids double compilation
	keyResult := generateCacheKeyWithAST(config.ctx, config.cache, string(e), envOpts, *config.costLimit, config.cacheScope)

	// Check for compilation errors during key generation
	if keyResult.err != nil {
		return nil, fmt.Errorf("failed to compile expression %q: %w", e, keyResult.err)
	}

	// Unscoped cache keys cannot identify a custom type adapter, so unscoped
	// compilations only read or populate the cache when the environment uses
	// cel-go's default registry adapter. When WithCacheScope sets a non-empty
	// scope, the caller names the type environment explicitly, allowing
	// programs and their adapters to be cached and restored under that scope.
	// When envOpts is empty and no envFactory is registered, key generation
	// skips building a temporary cel.Env because plain cel.NewEnv() uses the
	// default registry.
	env, ast := keyResult.env, keyResult.ast
	if env == nil {
		if factory := getEnvFactory(); factory != nil {
			var err error
			if env, err = factory(config.ctx, envOpts...); err != nil {
				return nil, fmt.Errorf("failed to create CEL environment: %w", err)
			}
		}
	}
	var adapter types.Adapter
	cacheable := !keyResult.uncacheable
	if env != nil {
		adapter = env.CELTypeAdapter()
		cacheable = cacheable && (config.cacheScope != "" || hasDefaultAdapter(env))
	}

	// Try to get from cache. Cached programs are stored with their type
	// adapter, which a hit reuses so lazy and eager values adapt alike.
	var prog cel.Program
	var found bool
	if cacheable {
		prog, found = config.cache.Get(keyResult.key)
	}
	if found {
		if ap, ok := prog.(adaptedProgram); ok {
			adapter = ap.adapter
		}
		return &CompileResult{
			Program:      prog,
			Expression:   e,
			costLimit:    *config.costLimit,
			declaredVars: nil, // Use CompileWithVarDecls() for variable type tracking
			envOpts:      envOpts,
			adapter:      adapter,
		}, nil
	}

	// Check context before expensive program creation
	if err := config.ctx.Err(); err != nil {
		return nil, err
	}

	// Cache miss - create program from the AST we already have
	var err error

	// Create program with cost limit if specified
	var progOpts []cel.ProgramOption
	if *config.costLimit > 0 {
		progOpts = append(progOpts, cel.CostLimit(*config.costLimit))
	}

	if env == nil {
		if env, err = cel.NewEnv(envOpts...); err != nil {
			return nil, fmt.Errorf("failed to create CEL environment: %w", err)
		}
		adapter = env.CELTypeAdapter()
	}
	if ast == nil {
		// No AST from key generation: compile it now.
		var issues *cel.Issues
		ast, issues = env.Compile(string(e))
		if issues != nil && issues.Err() != nil {
			return nil, fmt.Errorf("failed to compile expression %q: %w", e, issues.Err())
		}
	}
	prog, err = env.Program(ast, progOpts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create program for expression %q: %w", e, err)
	}

	// Store in cache, paired with the adapter it was built with.
	if cacheable {
		config.cache.Put(keyResult.key, adaptedProgram{Program: prog, adapter: adapter}, string(e))
	}

	return &CompileResult{
		Program:      prog,
		Expression:   e,
		costLimit:    *config.costLimit,
		declaredVars: nil, // Use CompileWithVarDecls() for variable type tracking
		envOpts:      envOpts,
		adapter:      adapter,
	}, nil
}

// Eval evaluates the compiled CEL program with the provided variables.
// Variables should be a map where keys match the variable names declared
// during compilation. Returns the result as 'any' - use the generic
// EvalAs[T]() function for automatic type conversion and compile-time type safety.
//
// Example usage:
//
//	expr := celexp.Expression("name.startsWith('hello')")
//	result, _ := expr.Compile([]cel.EnvOption{cel.Variable("name", cel.StringType)})
//	value, err := result.Eval(map[string]any{"name": "hello world"})
//	if err != nil {
//	    return err
//	}
//	fmt.Println(value) // true
//
// For type-safe evaluation, use EvalAs[T]():
//
//	str, err := celexp.EvalAs[string](result, map[string]any{"name": "world"})
func (r *CompileResult) Eval(vars map[string]any) (any, error) {
	return r.EvalWithContext(context.Background(), vars)
}

// EvalWithContext evaluates the compiled CEL program with context support.
// Use this when you need to cancel evaluation (e.g., HTTP request timeout).
//
// Example usage:
//
//	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
//	defer cancel()
//	value, err := result.EvalWithContext(ctx, map[string]any{"name": "hello world"})
//	if errors.Is(err, context.DeadlineExceeded) {
//	    return fmt.Errorf("evaluation timed out")
//	}
func (r *CompileResult) EvalWithContext(ctx context.Context, vars map[string]any) (any, error) {
	if r == nil || r.Program == nil {
		return nil, fmt.Errorf("compile result or program is nil")
	}

	// Check context before evaluation
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	out, details, err := r.Program.ContextEval(ctx, vars)
	if err != nil {
		// Enrich cost-limit errors with actual cost vs limit
		if r.costLimit > 0 && isCostLimitError(err) {
			actualCost := uint64(0)
			if details != nil {
				if ac := details.ActualCost(); ac != nil {
					actualCost = *ac
				}
			}
			return nil, fmt.Errorf(
				"CEL expression cost limit exceeded (actual cost: %d, limit: %d) for expression %q: %w",
				actualCost, r.costLimit, r.Expression, err,
			)
		}

		// Enhanced error with variable type information
		varTypes := make(map[string]string)
		for k, v := range vars {
			varTypes[k] = fmt.Sprintf("%T", v)
		}

		declaredTypes := r.getDeclaredTypeNames()

		if len(declaredTypes) > 0 {
			return nil, fmt.Errorf(
				"failed to evaluate expression %q: %w\nVariable types provided: %v\nDeclared types: %v",
				r.Expression,
				err,
				varTypes,
				declaredTypes,
			)
		}
		return nil, fmt.Errorf(
			"failed to evaluate expression %q: %w\nVariable types: %v",
			r.Expression,
			err,
			varTypes,
		)
	}

	// Log actual cost at debug level for proactive optimization
	if r.costLimit > 0 && details != nil {
		if ac := details.ActualCost(); ac != nil {
			lgr := loggerFromContext(ctx)
			lgr.V(2).Info(
				"CEL expression evaluated",
				"expression", truncateExpr(string(r.Expression), 120),
				"actualCost", *ac,
				"costLimit", r.costLimit,
			)
		}
	}

	// A LazyMap view is never materialized, so it cannot be a result.
	if _, ok := out.(*lazyMapVal); ok {
		return nil, fmt.Errorf("expression %q returned a lazy map, which is never materialized; return one of its entries instead", r.Expression)
	}

	// Normalize a CEL null result to Go nil. Without this, cel-go's
	// Null.Value() returns structpb.NullValue_NULL_VALUE (integer 0), silently
	// coercing an explicit null into 0 for direct callers of Eval/EvalWithContext.
	return conversion.NullSafeValue(out), nil
}

// hasDefaultAdapter reports whether env uses cel-go's default type adapter:
// its own provider registry. Only *types.Registry pointers are compared, so
// arbitrary (possibly non-comparable) adapter types cannot panic.
func hasDefaultAdapter(env *cel.Env) bool {
	a, ok := env.CELTypeAdapter().(*types.Registry)
	p, okp := env.CELTypeProvider().(*types.Registry)
	return ok && okp && a == p
}

// isCostLimitError checks if an evaluation error is a cost limit exceeded error.
// NOTE: cel-go does not export a structured error type for cost limit violations,
// so we rely on matching the error message string. If cel-go changes the wording
// of "cost limit" in its error, this function will need updating.
func isCostLimitError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "cost limit")
}

// EvalAs evaluates the compiled CEL program and converts the result to the specified type T.
// This generic function provides compile-time type safety for common CEL result types.
//
// Supported types:
//   - string
//   - bool
//   - int (converted from int64)
//   - int64 (CEL's integer type)
//   - float64
//   - []string (for CEL lists of strings)
//   - []any (for CEL lists)
//   - map[string]any (for CEL maps)
//
// Example usage:
//
//	expr := celexp.Expression("'hello ' + name")
//	result, _ := expr.Compile([]cel.EnvOption{cel.Variable("name", cel.StringType)})
//	str, err := celexp.EvalAs[string](result, map[string]any{"name": "world"})
//	// str is "hello world"
//
//	expr = celexp.Expression("x > 10")
//	result, _ = expr.Compile([]cel.EnvOption{cel.Variable("x", cel.IntType)})
//	b, err := celexp.EvalAs[bool](result, map[string]any{"x": int64(15)})
//	// b is true
//
//	expr = celexp.Expression("[1, 2, 3]")
//	result, _ = expr.Compile([]cel.EnvOption{})
//	list, err := celexp.EvalAs[[]any](result, nil)
//	// list is []any{int64(1), int64(2), int64(3)}
func EvalAs[T any](r *CompileResult, vars map[string]any) (T, error) {
	return EvalAsWithContext[T](context.Background(), r, vars)
}

// EvalAsWithContext evaluates the compiled CEL program with context support and converts
// the result to the specified type T. Use this when you need cancellation or timeout support.
//
// Supported types:
//   - string
//   - bool
//   - int (converted from int64)
//   - int64 (CEL's integer type)
//   - float64
//   - []string (for CEL lists of strings)
//   - []any (for CEL lists)
//   - map[string]any (for CEL maps)
//
// Example usage with timeout:
//
//	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
//	defer cancel()
//	str, err := celexp.EvalAsWithContext[string](ctx, result, map[string]any{"name": "world"})
//	if errors.Is(err, context.DeadlineExceeded) {
//	    return fmt.Errorf("evaluation timed out")
//	}
func EvalAsWithContext[T any](ctx context.Context, r *CompileResult, vars map[string]any) (T, error) {
	var zero T

	if r == nil || r.Program == nil {
		return zero, fmt.Errorf("compile result or program is nil")
	}

	// Check context before evaluation
	if err := ctx.Err(); err != nil {
		return zero, err
	}

	out, _, err := r.Program.ContextEval(ctx, vars)
	if err != nil {
		return zero, fmt.Errorf("failed to evaluate expression %q: %w", r.Expression, err)
	}

	// Special handling for lists and maps - they need CEL conversion
	var result any
	var needsConversion bool

	// Check if T is []any, map[string]any, int, or []string using reflection on the zero value
	switch any(zero).(type) {
	case []any:
		needsConversion = true
		result, err = conversion.TryCelValueToGo(out)
		if err != nil {
			return zero, fmt.Errorf("failed to convert result of expression %q: %w", r.Expression, err)
		}
	case map[string]any:
		needsConversion = true
		result, err = conversion.TryCelValueToGo(out)
		if err != nil {
			return zero, fmt.Errorf("failed to convert result of expression %q: %w", r.Expression, err)
		}
	case int:
		// Convert int64 to int
		needsConversion = true
		rawValue := out.Value()
		if i64, ok := rawValue.(int64); ok {
			result = int(i64)
		} else {
			return zero, fmt.Errorf("expression result is %T, expected int64 for conversion to int", rawValue)
		}
	case []string:
		// Convert []any to []string
		needsConversion = true
		celList, convErr := conversion.TryCelValueToGo(out)
		if convErr != nil {
			return zero, fmt.Errorf("failed to convert result of expression %q: %w", r.Expression, convErr)
		}
		if anyList, ok := celList.([]any); ok {
			strList := make([]string, len(anyList))
			for i, v := range anyList {
				if s, ok := v.(string); ok {
					strList[i] = s
				} else {
					return zero, fmt.Errorf("list element at index %d is %T, not string", i, v)
				}
			}
			result = strList
		} else {
			return zero, fmt.Errorf("expression result is %T, not a list", celList)
		}
	default:
		result = conversion.NullSafeValue(out)
	}

	// Type assertion to convert to T
	typedResult, ok := result.(T)
	if !ok {
		if needsConversion {
			return zero, fmt.Errorf("expression result is %T, not %T", result, zero)
		}
		return zero, fmt.Errorf("expression result is %T, not %T", result, zero)
	}

	return typedResult, nil
}

// GetDeclaredVars returns information about all variables declared during compilation.
// This is useful for debugging, documentation generation, and validation.
//
// Returns a sorted slice of VarInfo for deterministic output.
// Returns nil if no variables were declared during compilation.
//
// Example:
//
//	expr := celexp.Expression("x + y")
//	result, _ := expr.Compile([]cel.EnvOption{
//	    cel.Variable("x", cel.IntType),
//	    cel.Variable("name", cel.StringType),
//	})
//	vars := result.GetDeclaredVars()
//	// Returns: []VarInfo{
//	//   {Name: "name", Type: "string", CelType: cel.StringType},
//	//   {Name: "x", Type: "int", CelType: cel.IntType},
//	// }
func (r *CompileResult) GetDeclaredVars() []VarInfo {
	if r == nil || r.declaredVars == nil || len(r.declaredVars) == 0 {
		return nil
	}

	result := make([]VarInfo, 0, len(r.declaredVars))
	for name, celType := range r.declaredVars {
		result = append(result, VarInfo{
			Name:    name,
			Type:    formatCelType(celType),
			CelType: celType,
		})
	}

	// Sort by name for deterministic output
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})

	return result
}

// formatCelType converts a CEL type to a human-readable string.
// This provides user-friendly type names for error messages and documentation.
func formatCelType(t *cel.Type) string {
	if t == nil {
		return "any"
	}

	typeStr := t.String()

	// Map common CEL type strings to more readable names
	switch typeStr {
	case "int":
		return "int"
	case "uint":
		return "uint"
	case "double":
		return "double"
	case "bool":
		return "bool"
	case "string":
		return "string"
	case "bytes":
		return "bytes"
	case "list":
		return "list"
	case "map":
		return "map"
	case "null_type":
		return "null"
	case "type":
		return "type"
	case "duration":
		return "duration"
	case "timestamp":
		return "timestamp"
	default:
		// For parameterized types like list(string) or map(string, int),
		// return the full type string
		return typeStr
	}
}

// NewParseEnv builds a CEL environment for parse-only AST inspection and syntax
// validation. It uses the registered environment factory -- which includes all
// custom extensions and optional types -- when available, so the parser
// recognizes exactly the same syntax the evaluation/runtime engine does. When no
// factory is registered (e.g. white-box unit tests within celexp), it falls back
// to a minimal environment with optional types enabled so optional access
// (_.?name, _[?"name"]) still parses.
//
// Routing every parse-only environment through this single constructor keeps
// syntax validation and evaluation from drifting apart.
func NewParseEnv(ctx context.Context) (*cel.Env, error) {
	if factory := getEnvFactory(); factory != nil {
		env, err := factory(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to create CEL environment: %w", err)
		}
		return env, nil
	}
	env, err := cel.NewEnv(cel.OptionalTypes())
	if err != nil {
		return nil, fmt.Errorf("failed to create CEL environment: %w", err)
	}
	return env, nil
}

// ValidateSyntax checks a CEL expression for parse errors without executing it
// or requiring any variable declarations. It parses with the same environment
// the runtime uses (via NewParseEnv), so any expression that evaluates
// successfully -- including optional access and chaining (_.?name) -- also
// validates successfully. Returns nil if the expression is syntactically valid.
func ValidateSyntax(ctx context.Context, expression string) error {
	env, err := NewParseEnv(ctx)
	if err != nil {
		return err
	}

	_, issues := env.Parse(expression)
	if issues != nil && issues.Err() != nil {
		return issues.Err()
	}
	return nil
}

// getDeclaredTypeNames returns a map of variable names to their human-readable type names.
// This is used for enhanced error messages.
func (r *CompileResult) getDeclaredTypeNames() map[string]string {
	if r == nil || r.declaredVars == nil {
		return nil
	}

	result := make(map[string]string, len(r.declaredVars))
	for name, celType := range r.declaredVars {
		result[name] = formatCelType(celType)
	}
	return result
}
