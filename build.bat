@echo off
cd /d "%~dp0"
echo ========================================
echo   FreeToken Router build script
echo ========================================

where go >nul 2>&1
if errorlevel 1 (
    echo [ERROR] Go not found. Install: https://go.dev/dl/
    pause
    exit /b 1
)

if not exist "dist" mkdir "dist"

echo Building dist\FreeTokenRouter.exe ...
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -ldflags "-s -w -H windowsgui" -o "dist\FreeTokenRouter.exe" .
if errorlevel 1 (
    echo [ERROR] build failed
    pause
    exit /b 1
)

if not exist "dist\config.json" (
    copy /y "config.json" "dist\config.json" >nul
    echo [INFO] copied config template to dist. Fill in your API keys.
)

copy /y "README.md" "dist\README.md" >nul
copy /y "README.en.md" "dist\README.en.md" >nul
copy /y "CHANGELOG.md" "dist\CHANGELOG.md" >nul
copy /y "LICENSE" "dist\LICENSE" >nul
echo [INFO] copied docs to dist.

echo.
echo [OK] dist\FreeTokenRouter.exe
echo Run: double-click dist\FreeTokenRouter.exe
echo Docs: dist\README.md
echo.
pause
