package write

import "os"

func Write(path string) {
	os.WriteFile(path, nil, 0o600)
}
