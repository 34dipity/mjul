package config

import "os"

func Active() string { return os.Getenv("MJUL_ACTIVE") }
