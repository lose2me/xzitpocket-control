package sqlite

import (
	"strings"

	"modernc.org/sqlite"
)

func adminListOrderBy(key, order string, columns map[string]string, fallback, tieBreak string) string {
	column, ok := columns[strings.TrimSpace(key)]
	if !ok {
		return fallback + ", " + tieBreak
	}
	if strings.EqualFold(strings.TrimSpace(order), "desc") {
		return column + " DESC, " + tieBreak
	}
	return column + " ASC, " + tieBreak
}

func init() {
	sqlite.MustRegisterCollationUtf8("app_version_order", compareAppVersions)
}

// Compare consecutive digits as numbers so that 2.10 sorts after 2.9.
func compareAppVersions(left, right string) int {
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	for len(left) > 0 && len(right) > 0 {
		if isDigit(left[0]) && isDigit(right[0]) {
			i, j := 0, 0
			for i < len(left) && isDigit(left[i]) {
				i++
			}
			for j < len(right) && isDigit(right[j]) {
				j++
			}
			x, y := strings.TrimLeft(left[:i], "0"), strings.TrimLeft(right[:j], "0")
			if len(x) != len(y) {
				return len(x) - len(y)
			}
			if order := strings.Compare(x, y); order != 0 {
				return order
			}
			left, right = left[i:], right[j:]
			continue
		}
		if left[0] != right[0] {
			return int(left[0]) - int(right[0])
		}
		left, right = left[1:], right[1:]
	}
	return len(left) - len(right)
}
