@echo off
setlocal
pushd "%~dp0" || exit /b 1
echo RuleRelay Web: http://127.0.0.1:9080
echo First start: read receiver-data\setup.txt
echo Press Ctrl+C to stop the server.
RuleRelay.Receiver.exe
if errorlevel 1 pause
popd
