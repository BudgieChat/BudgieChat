package channel

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// DMKey sorts the ids with me in them, drops repeats and joins them with ':'.
// The same group of people always gets the same key, so the same channel.
func DMKey(me int64, others []int64, max int) (string, []int64, error) {
	ids := append([]int64{me}, others...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > max {
		return "", nil, fmt.Errorf("a dm can have at most %d people, you included", max)
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ":"), ids, nil
}
