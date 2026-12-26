// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package marshalling

import (
	"math"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

type funcLib struct {
	name        string
	compileOpts []cel.EnvOption
	programOpts []cel.ProgramOption
}

func (l *funcLib) LibraryName() string {
	return l.name
}

func (l *funcLib) CompileOptions() []cel.EnvOption {
	return l.compileOpts
}

func (l *funcLib) ProgramOptions() []cel.ProgramOption {
	return l.programOpts
}

func estimateArgSize(estimator cost.Estimator, node cost.AstNode) cost.SizeEstimate {
	if l := node.ComputedSize(); l != nil {
		return *l
	}
	if estimator != nil {
		if l := estimator.EstimateSize(node); l != nil {
			return *l
		}
	}
	return cost.SizeEstimate{Min: 0, Max: math.MaxUint64}
}

func actualStringByteLen(val ref.Val) uint64 {
	if val == nil {
		return 0
	}
	if s, ok := val.Value().(string); ok {
		n := len(s)
		if n > 0 {
			return uint64(n)
		}
		return 0
	}
	return actualContainerSize(val)
}

func actualContainerSize(val ref.Val) uint64 {
	if val == nil {
		return 0
	}
	if sz, ok := val.(traits.Sizer); ok {
		if n, ok := sz.Size().(types.Int); ok && n > 0 {
			return uint64(n)
		}
		return 0
	}
	return 1
}

func safeAddUint64(x, y uint64) uint64 {
	if y > 0 && x > math.MaxUint64-y {
		return math.MaxUint64
	}
	return x + y
}

func scaledByteCost(byteLen uint64, factor float64) uint64 {
	scaled := math.Ceil(float64(byteLen) * factor)
	if scaled >= float64(math.MaxUint64) {
		return math.MaxUint64
	}
	if scaled <= 0 {
		return 0
	}
	return uint64(scaled)
}

func unaryStringScanCostOptions(overloadID string, factor float64) (cel.EnvOption, cel.ProgramOption) {
	estOpt := cel.CostEstimatorOptions(
		cost.OverloadCostEstimate(overloadID, func(estimator cost.Estimator, _ *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
			if len(args) != 1 {
				return nil
			}
			sz := estimateArgSize(estimator, args[0])
			minCost := sz.MultiplyByCostFactor(factor).Add(cost.FixedCostEstimate(1))
			maxBytes := sz.Multiply(cost.FixedSizeEstimate(utf8.UTFMax))
			maxCost := maxBytes.MultiplyByCostFactor(factor).Add(cost.FixedCostEstimate(1))
			est := cost.Estimate{Min: minCost.Min, Max: maxCost.Max}
			resSize := cost.SizeEstimate{Min: 0, Max: maxBytes.Max}
			return cost.NewCallEstimate(est, &resSize)
		}),
	)

	tracker := func(args []ref.Val, _ ref.Val) *uint64 {
		if len(args) != 1 {
			return nil
		}
		actualCost := safeAddUint64(1, scaledByteCost(actualStringByteLen(args[0]), factor))
		return &actualCost
	}
	progOpt := cel.CostTrackerOptions(
		cost.OverloadTracker(overloadID, tracker),
	)
	return estOpt, progOpt
}

const marshallingTraversalFactor = cost.StringTraversalCostFactor
