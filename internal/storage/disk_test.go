package storage

import (
	"os"
	"testing"
)

// TestOpenData 检查递归建目录、文件冲突和只读目录。
func TestOpenData(t *testing.T) {
	dir := t.TempDir() + "/parent/data"
	root, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("目录权限过宽")
	}
	if err := os.WriteFile(dir+"/file", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir + "/file"); err == nil {
		t.Fatal("接受了普通文件")
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0700)
		if _, err := Open(dir); err == nil {
			t.Fatal("接受了只读目录")
		}
	}
}
