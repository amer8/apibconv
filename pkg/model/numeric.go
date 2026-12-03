package model

import (
	"cmp"
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
)

// NumericLiterals holds source numbers whose spelling cannot safely be recovered
// from the float64 fields. Keys are minimum, maximum and multipleOf.
type NumericLiterals map[string]JSONNumber

// Retained returns the exact literal while its associated model value is unchanged.
// Clearing or editing a float64 constraint takes precedence over its source literal.
func (n NumericLiterals) Retained(key string, value *float64) JSONNumber {
	literal := n[key]
	if value == nil || literal == "" {
		return ""
	}
	f, err := strconv.ParseFloat(string(literal), 64)
	if err != nil || f != *value || !json.Valid([]byte(literal)) {
		return ""
	}
	return literal
}

// Compare orders two finite numeric constraints, including source decimals
// that have the same float64 approximation. An empty key denotes a Go value.
func (n NumericLiterals) Compare(keyA string, a float64, keyB string, b float64) int {
	if a != b {
		return cmp.Compare(a, b)
	}
	literalA, literalB := n.Retained(keyA, &a), n.Retained(keyB, &b)
	if literalA == literalB {
		return 0
	}
	fallback := strconv.FormatFloat(a, 'g', -1, 64)
	signA, orderA, digitsA := decimalMagnitude(string(literalA), fallback)
	signB, orderB, digitsB := decimalMagnitude(string(literalB), fallback)
	if signA != signB {
		return cmp.Compare(signA, signB)
	}
	if order := orderA.Cmp(orderB); order != 0 {
		return signA * order
	}
	return signA * strings.Compare(digitsA, digitsB)
}

// Compare by sign, decimal point position and significant digits. Keeping the
// exponent separate avoids expanding powers of ten for very small bounds.
func decimalMagnitude(literal, fallback string) (sign int, order *big.Int, digits string) {
	if literal == "" {
		literal = fallback
	}
	mantissa, exponent, _ := strings.Cut(strings.ToLower(literal), "e")
	mantissa, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits = strings.TrimLeft(whole+fraction, "0")
	order = new(big.Int)
	if digits == "" {
		return 0, order, ""
	}
	if exponent != "" {
		order.SetString(exponent, 10)
	}
	order.Add(order, big.NewInt(int64(len(digits)-len(fraction))))
	sign = 1
	if negative {
		sign = -1
	}
	return sign, order, strings.TrimRight(digits, "0")
}
