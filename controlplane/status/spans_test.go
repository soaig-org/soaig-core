package status

import (
	"slices"
	"testing"
	"time"
)

func minutes(pairs ...int) spans {
	var list spans
	for i := 0; i < len(pairs); i += 2 {
		list = append(list, span{time.Unix(int64(pairs[i])*60, 0), time.Unix(int64(pairs[i+1])*60, 0)})
	}
	return list
}

func TestSpans(t *testing.T) {
	for name, test := range map[string]struct{ got, want spans }{
		"union in any order":  {union(minutes(5, 7, 1, 3, 2, 4, 9, 9)), minutes(1, 4, 5, 7)},
		"union inside":        {union(minutes(1, 9, 2, 3)), minutes(1, 9)},
		"union that touches":  {union(minutes(1, 2, 2, 3)), minutes(1, 3)},
		"both":                {both(minutes(1, 5, 7, 9), minutes(4, 8)), minutes(4, 5, 7, 8)},
		"both without common": {both(minutes(1, 2), minutes(3, 4)), nil},
		"without":             {without(minutes(1, 9), minutes(0, 2, 4, 5, 8, 12)), minutes(2, 4, 5, 8)},
		"without everything":  {without(minutes(1, 2), minutes(0, 5)), nil},
	} {
		if !slices.Equal(test.got, test.want) {
			t.Errorf("%s: got %v", name, test.got)
		}
	}
	if got := minutes(1, 4, 5, 7).total(); got != 5*time.Minute {
		t.Errorf("got %v", got)
	}
}
