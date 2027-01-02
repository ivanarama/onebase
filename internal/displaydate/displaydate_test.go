package displaydate

import (
	"testing"
	"time"
)

func TestLocal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset int
		in     time.Time
		want   string
	}{
		{"восток, местная полночь", 5, time.Date(2026, 12, 28, 19, 0, 0, 0, time.UTC), "29.12.2026 00:00"},
		{"запад, местная полночь", -5, time.Date(2026, 12, 29, 5, 0, 0, 0, time.UTC), "29.12.2026 00:00"},
		{"восток, пустая дата", 5, time.Time{}, "01.01.0001 00:00"},
		{"запад, пустая дата", -5, time.Time{}, "01.01.0001 00:00"},
		{"запад, пустая дата в местной зоне драйвера", -5, time.Time{}.In(time.FixedZone("", -5*3600)), "01.01.0001 00:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := time.Local
			time.Local = time.FixedZone("", tc.offset*3600)
			t.Cleanup(func() { time.Local = saved })

			got := Local(tc.in)
			if text := got.Format("02.01.2006 15:04"); text != tc.want {
				t.Errorf("Local(%v) = %q, ждали %q", tc.in, text, tc.want)
			}
			if !got.Equal(tc.in) {
				t.Errorf("момент изменился: было %v, стало %v", tc.in, got)
			}
		})
	}
}
