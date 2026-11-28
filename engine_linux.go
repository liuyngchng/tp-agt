//go:build linux

package main

import _ "embed"

//go:embed engine/claude
var engineBlob []byte

// engineFileName 是解压到临时目录后的引擎可执行文件名。
const engineFileName = "claude"
