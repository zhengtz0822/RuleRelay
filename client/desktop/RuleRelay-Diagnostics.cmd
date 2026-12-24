@echo off
setlocal
pushd "%~dp0" || exit /b 1
echo RuleRelay startup diagnostics
echo Folder: %CD%
echo Architecture: %PROCESSOR_ARCHITECTURE% %PROCESSOR_ARCHITEW6432%
ver
echo.
set "MISSING=0"
for %%F in (RuleRelay.Desktop.exe RuleRelay.Desktop.dll RuleRelay.Desktop.deps.json RuleRelay.Desktop.runtimeconfig.json hostfxr.dll hostpolicy.dll coreclr.dll clrjit.dll System.Private.CoreLib.dll PresentationFramework.dll WindowsBase.dll wpfgfx_cor3.dll PresentationNative_cor3.dll vcruntime140_cor3.dll rule-relay.exe network-core\mihomo.exe network-core\wintun.dll) do (
    if not exist "%%F" (
        echo Missing: %%F
        set "MISSING=1"
    )
)
if "%MISSING%"=="1" (
    echo.
    echo Extract the entire RuleRelay archive again and check whether files were removed or blocked.
    pause
    popd
    exit /b 2
)
if not exist "data" mkdir "data" 2>nul
set "DOTNET_HOST_TRACE=1"
set "DOTNET_HOST_TRACE_VERBOSITY=4"
set "DOTNET_HOST_TRACEFILE=%CD%\data\startup-host.log"
if not exist "data" set "DOTNET_HOST_TRACEFILE=%TEMP%\RuleRelay-startup-host.log"
echo All key runtime files are present.
echo Host trace: %DOTNET_HOST_TRACEFILE%
echo Application log: %CD%\data\startup.log
echo.
echo Starting RuleRelay. Close its window when finished.
start "" /wait "%CD%\RuleRelay.Desktop.exe"
set "RESULT=%ERRORLEVEL%"
echo.
echo RuleRelay exited with code %RESULT%.
echo If the window did not open, send the startup-host.log and startup.log files to the maintainer.
pause
popd
exit /b %RESULT%
