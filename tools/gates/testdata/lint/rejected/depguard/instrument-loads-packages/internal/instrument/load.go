package instrument

import "os/exec"

func Load() error { return exec.Command("go", "list").Run() }
