package stage

import (
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

func independentFile(path string, _ fs.FileInfo) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info)
	return f.Close() == nil && err == nil && info.NumberOfLinks == 1
}
