package keeper

import "regexp"

func newMarketIDRegexp() *regexp.Regexp {
	return regexp.MustCompile(`^[A-Z0-9_]{2,32}$`)
}
