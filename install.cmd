@echo off
setlocal EnableExtensions DisableDelayedExpansion

rem One-command source installer for agy-byom on Windows (cmd.exe, zero PowerShell).
set "REPO_DIR=%~dp0"
if "%REPO_DIR:~-1%"=="\" set "REPO_DIR=%REPO_DIR:~0,-1%"
set "BIN_DIR=%LOCALAPPDATA%\agy-byom\bin"
set "BIN_PATH=%BIN_DIR%\agy-byom.exe"

where go >nul 2>&1
if errorlevel 1 (
    echo Error: Go 1.26+ is required to build agy-byom from source. 1>&2
    exit /b 1
)
where node >nul 2>&1
if errorlevel 1 (
    echo Error: Node.js is required to build BYOM Studio UI assets. 1>&2
    exit /b 1
)

echo ==^> Syncing embedded plugin ^& building agy-byom.exe...
if not exist "%BIN_DIR%" mkdir "%BIN_DIR%"
if errorlevel 1 (
    echo Error: Could not create %BIN_DIR%. 1>&2
    exit /b 1
)

pushd "%REPO_DIR%"
node scripts\build_studio.mjs
if errorlevel 1 (
    popd
    exit /b 1
)

if not exist "internal\plugin\dist" mkdir "internal\plugin\dist"
robocopy "%REPO_DIR%\plugin" "%REPO_DIR%\internal\plugin\dist" /MIR /XD "%REPO_DIR%\plugin\sidecars\byom_studio\src" /NFL /NDL /NJH /NJS /NP >nul
if errorlevel 8 (
    echo Error: Failed to mirror plugin\ to internal\plugin\dist\. 1>&2
    popd
    exit /b 1
)

go build -trimpath -ldflags="-s -w" -o "%BIN_PATH%" .\cmd\agy-byom
if errorlevel 1 (
    popd
    exit /b 1
)
popd
echo Installed binary: %BIN_PATH%

call :ensure_user_path "%BIN_DIR%"

echo ==^> Installing Startup launcher ^& Antigravity integration...
"%BIN_PATH%" install --sync
if errorlevel 1 exit /b %ERRORLEVEL%

echo ==^> Installing Antigravity plugin (BYOM Studio, MCP, Hooks)...
"%BIN_PATH%" install-plugin --source "%REPO_DIR%\plugin"
if errorlevel 1 exit /b %ERRORLEVEL%

echo ==^> Running diagnostics...
"%BIN_PATH%" doctor

echo.
echo Ready!
echo   1. Open Antigravity IDE -^> right pane -^> BYOM Studio
echo   2. Add a provider, paste your Base URL ^& API key, pick or fetch models, and click Save ^& Apply.
exit /b 0

:ensure_user_path
set "TARGET_DIR=%~1"
set "REG_TYPE=REG_EXPAND_SZ"
set "USER_PATH="

for /f "tokens=1,2,*" %%A in ('reg.exe query "HKCU\Environment" /v Path 2^>nul ^| findstr /I /R "^[ ]*Path[ ][ ]*REG_"') do (
    set "REG_TYPE=%%B"
    set "USER_PATH=%%C"
)

set "ALREADY_ON_PATH=0"
if defined USER_PATH (
    echo ";%USER_PATH%;" | findstr /I /L /C:";%TARGET_DIR%;" /C:";%TARGET_DIR%\;" >nul 2>&1
    if not errorlevel 1 set "ALREADY_ON_PATH=1"
)
if "%ALREADY_ON_PATH%"=="1" exit /b 0

set "CLEAN_PATH=%USER_PATH%"
:trim_leading
if defined CLEAN_PATH if "%CLEAN_PATH:~0,1%"==";" (
    set "CLEAN_PATH=%CLEAN_PATH:~1%"
    goto :trim_leading
)
:trim_trailing
if defined CLEAN_PATH if "%CLEAN_PATH:~-1%"==";" (
    set "CLEAN_PATH=%CLEAN_PATH:~0,-1%"
    goto :trim_trailing
)

if defined CLEAN_PATH (
    set "NEW_PATH=%CLEAN_PATH%;%TARGET_DIR%"
) else (
    set "NEW_PATH=%TARGET_DIR%"
)

reg.exe add "HKCU\Environment" /v Path /t "%REG_TYPE%" /d "%NEW_PATH%" /f >nul
if errorlevel 1 (
    echo WARNING: Could not add %TARGET_DIR% to user PATH via reg.exe.
    exit /b 0
)
set "PATH=%PATH%;%TARGET_DIR%"
echo Added %TARGET_DIR% to user PATH.
exit /b 0
