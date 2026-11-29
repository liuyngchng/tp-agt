@echo off
setlocal

rem ======================================================================
rem tp-agt Windows (amd64) 编译打包脚本
rem 产物: dist\tp-agt-windows-amd64.exe 和 dist\tp-agt-windows-amd64.zip
rem 依赖: Go 1.24+、tar(Win10+ 自带)、curl(Win10+ 自带)、PowerShell(打包用)
rem 用法: build.bat [引擎版本]   例如: build.bat 0.3.332
rem ======================================================================

set "SCRIPT_DIR=%~dp0"
cd /d "%SCRIPT_DIR%"

set "ENGINE_VERSION=%~1"
if "%ENGINE_VERSION%"=="" set "ENGINE_VERSION=0.3.332"

set "CACHE_DIR=%SCRIPT_DIR%cache"
set "DIST_DIR=%SCRIPT_DIR%dist"
set "GARBLE=%USERPROFILE%\go\bin\garble.exe"
set "ENGINE_DIR=%SCRIPT_DIR%engine"
set "ENGINE_TGZ=%CACHE_DIR%\claude-agent-sdk-win32-x64-%ENGINE_VERSION%.tgz"
set "ENGINE_URL=https://registry.npmjs.org/@anthropic-ai/claude-agent-sdk-win32-x64/-/claude-agent-sdk-win32-x64-%ENGINE_VERSION%.tgz"
set "ENGINE_EXE=%ENGINE_DIR%\claude.exe"
set "OUT_EXE=%DIST_DIR%\tp-agt-windows-amd64.exe"
set "OUT_ZIP=%DIST_DIR%\tp-agt-windows-amd64.zip"

echo === 构建 tp-agt Windows 版（引擎 %ENGINE_VERSION%）===

rem ---- 1. 下载 win32-x64 引擎 ----
if not exist "%CACHE_DIR%" mkdir "%CACHE_DIR%"
if exist "%ENGINE_TGZ%" (
    echo [1/5] 引擎 tgz 已存在，跳过下载
) else (
    echo [1/5] 下载 claude-agent-sdk-win32-x64-%ENGINE_VERSION%.tgz ...
    curl -L --fail -o "%ENGINE_TGZ%" "%ENGINE_URL%"
    if errorlevel 1 (
        echo 错误: 下载失败，请检查网络或版本号 %ENGINE_VERSION%
        exit /b 1
    )
)

rem ---- 2. 解压 claude.exe 到 engine\ ----
echo [2/5] 解压 claude.exe 到 engine\
if not exist "%ENGINE_DIR%" mkdir "%ENGINE_DIR%"
tar -xzf "%ENGINE_TGZ%" -C "%CACHE_DIR%" package/claude.exe
if errorlevel 1 (
    echo 错误: 解压失败
    exit /b 1
)
if not exist "%CACHE_DIR%\package\claude.exe" (
    echo 错误: 压缩包内未找到 package\claude.exe
    exit /b 1
)
copy /y "%CACHE_DIR%\package\claude.exe" "%ENGINE_EXE%" >nul

rem ---- 3. 编译 Go（Windows/amd64，静态，内嵌 claude.exe）----
echo [3/5] garble build ...
if not exist "%DIST_DIR%" mkdir "%DIST_DIR%"
set "GOOS=windows"
set "GOARCH=amd64"
set "CGO_ENABLED=0"
if not exist "%GARBLE%" (
    echo ERROR: missing garble. Install with: go install mvdan.cc/garble@v0.14.2
    exit /b 1
)
"%GARBLE%" -literals -tiny build -o "%OUT_EXE%" .
if errorlevel 1 (
    echo 错误: 编译失败
    exit /b 1
)

rem ---- 4. 附带配置模板 ----
echo [4/5] 准备 cfg.yml
copy /y "%SCRIPT_DIR%cfg.template.yml" "%DIST_DIR%\cfg.yml" >nul

rem ---- 5. 打包 zip ----
echo [5/5] 打包 %OUT_ZIP%
powershell -NoProfile -Command "Compress-Archive -Path '%OUT_EXE%','%DIST_DIR%\cfg.yml' -DestinationPath '%OUT_ZIP%' -Force"
if errorlevel 1 (
    echo 错误: 打包失败
    exit /b 1
)

echo.
echo === 完成 ===
echo 二进制: %OUT_EXE%
echo 压缩包: %OUT_ZIP%
echo 使用: 解压 zip 后，把 tp-agt-windows-amd64.exe 和 cfg.yml 放同目录，
echo       填好 cfg.yml 的 base_url/api_key/model 后即可运行。
