@echo off
rem Hands the current RDP session, unlocked, over to the console (the monitor at the GPU).
rem The RDP connection is closed then, all programs keep running and winstream can capture.
rem Must run as administrator.
tscon %SESSIONNAME% /dest:console
if errorlevel 1 (
  echo tscon failed. Run as administrator?
  pause
)
