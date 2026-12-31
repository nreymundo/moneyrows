package importer

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/nreymundo/moneyrows/internal/transactions"
)

var decimal = regexp.MustCompile(`^([0-9]*)(?:[.,]([0-9]{1,2}))?$`)

func Amount(raw string) (int64, bool) {
	cents, ok := exactCents(strings.TrimSpace(raw))
	if !ok || cents < 1 || cents > transactions.MaxAmountCents {
		return 0, false
	}
	return cents, true
}

func exactCents(raw string) (int64, bool) {
	parts := decimal.FindStringSubmatch(raw)
	if parts == nil || raw == "" {
		return 0, false
	}
	cents, err := strconv.ParseInt(parts[1]+(parts[2] + "00")[:2], 10, 64)
	return cents, err == nil
}
