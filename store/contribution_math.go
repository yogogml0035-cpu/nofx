package store

import (
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

const contributionDisplayDigits = 18

func contributionRat(raw string, fallback float64) (*big.Rat, error) {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		r, ok := new(big.Rat).SetString(raw)
		if !ok {
			return nil, fmt.Errorf("invalid decimal %q", raw)
		}
		return r, nil
	}
	return contributionFloatRat(fallback), nil
}

func contributionFloatRat(v float64) *big.Rat {
	if v == 0 {
		return new(big.Rat)
	}
	s := strconv.FormatFloat(v, 'f', -1, 64)
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		panic(fmt.Sprintf("invalid float decimal %q", s))
	}
	return r
}

func contributionFormatRat(r *big.Rat) string {
	if r == nil || r.Sign() == 0 {
		return "0"
	}
	s := r.FloatString(contributionDisplayDigits)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func contributionRatAbs(r *big.Rat) *big.Rat {
	if r == nil {
		return new(big.Rat)
	}
	return new(big.Rat).Abs(r)
}

func contributionNearlyEqual(a, b *big.Rat) bool {
	if a == nil {
		a = new(big.Rat)
	}
	if b == nil {
		b = new(big.Rat)
	}
	absA := contributionRatAbs(a)
	absB := contributionRatAbs(b)
	scale := absA
	if absB.Cmp(scale) > 0 {
		scale = absB
	}
	if scale.Sign() == 0 {
		return true
	}
	diff := new(big.Rat).Sub(a, b)
	diff.Abs(diff)
	limit := new(big.Rat).Mul(scale, new(big.Rat).SetFrac64(1, 1_000_000_000))
	return diff.Cmp(limit) <= 0
}

func contributionUniqueSorted(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func contributionUniqueInt64(values []int64) []int64 {
	seen := make(map[int64]bool, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if value == 0 || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func contributionMergeRat(dst **big.Rat, value *big.Rat) {
	if value == nil {
		return
	}
	if *dst == nil {
		*dst = new(big.Rat).Set(value)
		return
	}
	(*dst).Add(*dst, value)
}
