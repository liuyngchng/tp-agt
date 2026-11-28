//go:build windows

package main

import _ "embed"

//go:embed engine/claude.exe
var engineBlob []byte

// engineFileName 是解压到临时目录后的引擎可执行文件名。
const engineFileName = "claude.exe"
