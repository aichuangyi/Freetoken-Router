@echo off
cd /d "%~dp0"
echo ========================================
echo   FreeToken Router - clean packaging
echo ========================================

where go >nul 2>&1
if errorlevel 1 (
    echo [ERROR] Go not found. Install: https://go.dev/dl/
    pause
    exit /b 1
)

rem 版本号单一来源：version.go 的 const Version（避免打包脚本与程序版本脱节）
set "VER="
for /f "usebackq tokens=4 delims= " %%v in (`findstr /c:"const Version" version.go`) do set "VER=%%v"
if not defined VER set "VER=0.0.0"
set "VER=%VER:"=%"

set "TMP=%TEMP%\ftr-%VER%"
if exist "%TMP%" rmdir /s /q "%TMP%"
mkdir "%TMP%"

echo Building FreeTokenRouter.exe ...
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -ldflags "-s -w -H windowsgui" -o "%TMP%\FreeTokenRouter.exe" .
if errorlevel 1 (
    echo [ERROR] build failed
    pause
    exit /b 1
)

echo Copying docs ...
copy /y "README.md" "%TMP%\README.md" >nul
copy /y "README.en.md" "%TMP%\README.en.md" >nul
copy /y "CHANGELOG.md" "%TMP%\CHANGELOG.md" >nul
copy /y "LICENSE" "%TMP%\LICENSE" >nul
mkdir "%TMP%\docs"
copy /y "docs\CONFIG.md" "%TMP%\docs\CONFIG.md" >nul
copy /y "docs\OPERATIONS.md" "%TMP%\docs\OPERATIONS.md" >nul
copy /y "docs\BUILD.md" "%TMP%\docs\BUILD.md" >nul

echo Copying clean config template ...
copy /y "config.json" "%TMP%\config.json" >nul

echo Creating FreeTokenRouter-v%VER%.zip ...
powershell -Command "Compress-Archive -Path '%TMP%\*' -DestinationPath 'FreeTokenRouter-v%VER%.zip' -Force"
if errorlevel 1 (
    echo [ERROR] zip failed
    pause
    exit /b 1
)

rmdir /s /q "%TMP%"

echo.
echo [OK] FreeTokenRouter-v%VER%.zip
echo.
pause
