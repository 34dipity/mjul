package schedule

import "time"

func Deadline(d time.Duration) time.Time { return time.Now().Add(d) }
