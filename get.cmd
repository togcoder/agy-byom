@echo off
setlocal EnableExtensions DisableDelayedExpansion

rem agy-byom one-liner installer (Windows cmd.exe, zero PowerShell).
rem
rem   curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o get.cmd && get.cmd
rem
rem Env overrides:
rem   AGY_BYOM_VERSION         pin a tag (default: latest)
rem   AGY_BYOM_SKIP_CHECKSUM=1 skip SHA-256 verification (NOT recommended)

set "REPO=minhdevtry/agy-byom"
set "BIN_DIR=%LOCALAPPDATA%\agy-byom\bin"
set "BIN_PATH=%BIN_DIR%\agy-byom.exe"
set "TMP_BIN=%BIN_DIR%\agy-byom.exe.download"
set "SUMS_TMP=%TEMP%\agy-byom-SHA256SUMS-%RANDOM%.txt"

rem Detect architecture.
set "WIN_ARCH=%PROCESSOR_ARCHITECTURE%"
if defined PROCESSOR_ARCHITEW6432 set "WIN_ARCH=%PROCESSOR_ARCHITEW6432%"
if /I "%WIN_ARCH%"=="ARM64" (
    echo Error: No Windows arm64 release binary is published yet; build from source. 1>&2
    exit /b 1
)
if /I not "%WIN_ARCH%"=="AMD64" (
    echo Error: 32-bit or unsupported Windows architecture: %WIN_ARCH% 1>&2
    exit /b 1
)

where curl.exe >nul 2>&1
if errorlevel 1 (
    echo Error: curl.exe is required ^(built into Windows 10/11^). 1>&2
    exit /b 1
)

if defined AGY_BYOM_VERSION (
    set "TAG=%AGY_BYOM_VERSION%"
    set "BASE_URL=https://github.com/%REPO%/releases/download/%AGY_BYOM_VERSION%"
) else (
    set "TAG=latest"
    set "BASE_URL=https://github.com/%REPO%/releases/latest/download"
)
set "ASSET=agy-byom-windows-amd64.exe"

echo ==^> Installing agy-byom (%TAG%, windows/amd64)...
if not exist "%BIN_DIR%" mkdir "%BIN_DIR%"
if errorlevel 1 (
    echo Error: Could not create %BIN_DIR%. 1>&2
    exit /b 1
)

curl.exe -fsSL -o "%TMP_BIN%" "%BASE_URL%/%ASSET%"
if errorlevel 1 (
    del /F /Q "%TMP_BIN%" >nul 2>&1
    echo Error: Could not download %ASSET%. If no release exists yet, clone the repo and run install.cmd ^(requires Go 1.26+^). 1>&2
    exit /b 1
)

if "%AGY_BYOM_SKIP_CHECKSUM%"=="1" (
    echo WARNING: AGY_BYOM_SKIP_CHECKSUM=1 - skipping SHA-256 verification.
    echo WARNING: The downloaded binary will be installed WITHOUT integrity checks.
) else (
    call :verify_checksum
    if errorlevel 1 (
        del /F /Q "%TMP_BIN%" "%SUMS_TMP%" >nul 2>&1
        exit /b 1
    )
    del /F /Q "%SUMS_TMP%" >nul 2>&1
)

call :swap_binary
if errorlevel 1 (
    del /F /Q "%TMP_BIN%" >nul 2>&1
    exit /b 1
)
echo Downloaded release binary: %BIN_PATH%

call :ensure_user_path "%BIN_DIR%"

echo ==^> Installing background service ^& Antigravity integration...
"%BIN_PATH%" install --sync
if errorlevel 1 exit /b %ERRORLEVEL%

del /F /Q "%BIN_DIR%\agy-byom.exe.old*" >nul 2>&1

echo ==^> Installing BYOM Studio plugin...
"%BIN_PATH%" install-plugin
if errorlevel 1 exit /b %ERRORLEVEL%

echo ==^> Running diagnostics...
"%BIN_PATH%" doctor

echo.
echo Ready!
echo   1. Open Antigravity (App 2.0 or IDE) -^> BYOM Studio sidecar
echo   2. Pick a provider preset, click Detect Local (Ollama/LM Studio), or Sign in with ChatGPT.
echo   3. Save ^& Apply and restart Antigravity once - your models appear in the picker, Orchestrator, and Executor.
exit /b 0

:verify_checksum
curl.exe -fsSL -o "%SUMS_TMP%" "%BASE_URL%/SHA256SUMS.txt"
if errorlevel 1 (
    echo Error: Could not download %BASE_URL%/SHA256SUMS.txt - refusing to install an unverified binary. Set AGY_BYOM_SKIP_CHECKSUM=1 to skip verification ^(not recommended^). 1>&2
    exit /b 1
)

set "EXPECTED="
for /f "usebackq tokens=1,2" %%A in ("%SUMS_TMP%") do (
    if /I "%%B"=="%ASSET%" set "EXPECTED=%%A"
    if /I "%%B"=="*%ASSET%" set "EXPECTED=%%A"
)
if not defined EXPECTED (
    echo Error: No checksum entry for %ASSET% in SHA256SUMS.txt - refusing to install an unverified binary. Set AGY_BYOM_SKIP_CHECKSUM=1 to skip verification ^(not recommended^). 1>&2
    exit /b 1
)
rem Strip a possible UTF-8 BOM or prefix by keeping the last 64 characters.
if not "%EXPECTED:~64%"=="" set "EXPECTED=%EXPECTED:~-64%"

where certutil.exe >nul 2>&1
if errorlevel 1 (
    echo Error: certutil.exe is required for SHA-256 verification. Set AGY_BYOM_SKIP_CHECKSUM=1 to skip verification ^(not recommended^). 1>&2
    exit /b 1
)

set "ACTUAL="
for /f "usebackq delims=" %%L in (`certutil.exe -hashfile "%TMP_BIN%" SHA256`) do (
    call :parse_certutil_line "%%L"
)
if not defined ACTUAL (
    echo Error: Could not compute SHA-256 hash of %TMP_BIN% - aborting. 1>&2
    exit /b 1
)
if /I not "%ACTUAL%"=="%EXPECTED%" (
    echo Error: Checksum mismatch for %ASSET% - aborting. 1>&2
    exit /b 1
)
echo Checksum verified
exit /b 0

:parse_certutil_line
set "LINE=%~1"
echo %LINE% | findstr /I /C:"SHA256" /C:"CertUtil" >nul 2>&1
if not errorlevel 1 exit /b 0
set "LINE=%LINE: =%"
if not "%LINE%"=="" set "ACTUAL=%LINE%"
exit /b 0

:swap_binary
if not exist "%BIN_PATH%" (
    move /Y "%TMP_BIN%" "%BIN_PATH%" >nul
    if errorlevel 1 (
        echo Error: Could not move %TMP_BIN% to %BIN_PATH%. 1>&2
        exit /b 1
    )
    exit /b 0
)

set "BACKUP=%BIN_PATH%.old"
set "MOVED_OLD=0"
for /L %%I in (1,1,5) do (
    if "%MOVED_OLD%"=="0" (
        if exist "%BACKUP%" (
            del /F /Q "%BACKUP%" >nul 2>&1
            if exist "%BACKUP%" set "BACKUP=%BIN_PATH%.old.%RANDOM%-%%I"
        )
        move /Y "%BIN_PATH%" "%BACKUP%" >nul 2>&1
        if not errorlevel 1 (
            set "MOVED_OLD=1"
        ) else (
            if "%%I"=="2" (
                echo Stopping running agy-byom process^(es^)...
                taskkill /IM agy-byom.exe /F >nul 2>&1
            )
            ping -n 2 127.0.0.1 >nul
        )
    )
)
if "%MOVED_OLD%"=="0" (
    echo Error: Could not replace %BIN_PATH% ^(is agy-byom still running or locked?^). 1>&2
    exit /b 1
)

move /Y "%TMP_BIN%" "%BIN_PATH%" >nul
if errorlevel 1 (
    if exist "%BACKUP%" if not exist "%BIN_PATH%" move /Y "%BACKUP%" "%BIN_PATH%" >nul 2>&1
    echo Error: Could not install new binary at %BIN_PATH%. 1>&2
    exit /b 1
)
exit /b 0

:ensure_user_path
set "TARGET_DIR=%~1"
set "REG_TYPE=REG_EXPAND_SZ"
set "USER_PATH="

for /f "tokens=1,2,*" %%A in ('reg.exe query "HKCU\Environment" /v Path 2^>nul ^| findstr /I /R "^[ ]*Path[ ][ ]*REG_"') do (
    set "REG_TYPE=%%B"
    set "USER_PATH=%%C"
)

rem Check if TARGET_DIR is already present in USER_PATH (case-insensitive).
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
echo Added %TARGET_DIR% to user PATH (restart terminals to pick it up)
exit /b 0
