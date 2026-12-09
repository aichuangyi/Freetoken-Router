@echo off
cd /d "%~dp0"
echo ========================================
echo   FreeToken Router v1.0.1 clean packaging
echo ========================================

where go >nul 2>&1
if errorlevel 1 (
    echo [ERROR] Go not found. Install: https://go.dev/dl/
    pause
    exit /b 1
)

set "TMP=%TEMP%\ftr-v1.0.1"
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

echo Copying clean config template ...
copy /y "config.json" "%TMP%\config.json" >nul

echo Creating FreeTokenRouter-v1.0.1.zip ...
powershell -Command "Compress-Archive -Path '%TMP%\*' -DestinationPath 'FreeTokenRouter-v1.0.1.zip' -Force"
if errorlevel 1 (
    echo [ERROR] zip failed
    pause
    exit /b 1
)

rmdir /s /q "%TMP%"

echo.
echo [OK] FreeTokenRouter-v1.0.1.zip
echo.
pause
