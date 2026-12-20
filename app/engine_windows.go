//go:build windows

package main

import _ "embed"

//go:embed engine/claude.exe
var engineBlob []byte

// EngineFileName 是解压到缓存目录后的引擎可执行文件名。
const EngineFileName = "claude.exe"
