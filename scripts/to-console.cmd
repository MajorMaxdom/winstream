@echo off
rem Hands the current RDP session, unlocked, over to the console (the monitor at the GPU).
rem The RDP connection is closed then, all programs keep running and winstream can capture.
rem Must run as administrator.
rem Uses the number of the session: %%SESSIONNAME%% is outdated in windows that were opened before RDP connected.
set ID=
for /f %%i in ('powershell -NoProfile -Command "(Get-Process -Id $PID).SessionId"') do set ID=%%i
tscon %ID% /dest:console
if errorlevel 1 (
  echo tscon failed for session %ID%. Run as administrator?
  pause
)
