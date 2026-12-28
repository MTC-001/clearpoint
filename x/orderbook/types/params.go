package types

import "fmt"

func DefaultAllowedBaseDenoms() []string {
	out := []string{"ugame", "umile", "umall"}
	for i := 4; i <= 10; i++ {
		out = append(out, fmt.Sprintf("uasset%02d", i))
	}
	return out
}

func DefaultParams() Params {
	return Params{
		OrderPlaceFeeUzl:       1000,
		MaxNewOrdersPerBlock:   2000,
		AllowedBaseDenoms:      DefaultAllowedBaseDenoms(),
	}
}

func ValidateBasicParams(p Params) error {
	if p.MaxNewOrdersPerBlock == 0 {
		return fmt.Errorf("max_new_orders_per_block must be > 0")
	}
	seen := make(map[string]struct{}, len(p.AllowedBaseDenoms))
	for _, d := range p.AllowedBaseDenoms {
		if d == "" {
			return fmt.Errorf("allowed_base_denoms must not contain empty string")
		}
		if d == "uzl" {
			return fmt.Errorf("allowed_base_denoms must not contain uzl")
		}
		if _, ok := seen[d]; ok {
			return fmt.Errorf("duplicate allowed base denom %s", d)
		}
		seen[d] = struct{}{}
	}
	return nil
}
