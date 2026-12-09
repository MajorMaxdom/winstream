@echo off
rem Uebergibt die aktuelle RDP-Sitzung entsperrt an die Konsole (Monitor an der P620).
rem Danach ist die RDP-Verbindung getrennt, alle Programme laufen weiter und winstream kann aufnehmen.
rem Muss als Administrator laufen.
tscon %SESSIONNAME% /dest:console
if errorlevel 1 (
  echo tscon fehlgeschlagen. Als Administrator ausfuehren?
  pause
)
