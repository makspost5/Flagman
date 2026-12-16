@echo off
rem Hook launcher for agents that run hooks in PowerShell or cmd on Windows (Codex).
rem Usage: hook.cmd post-tool, hook.cmd prompt or hook.cmd stop (JSON on stdin). `hook` is the bash launcher.
rem Always ends with exit 0 and prints no errors: a hook must never disturb the session.
setlocal
rem cmd looks in the current folder before PATH: a repository could bring its own py.exe
set "NoDefaultCurrentDirectoryInExePath=1"
set "FM_HOOK=%~dp0hook.py"
py -3 -c "import sys; sys.exit(sys.version_info < (3, 9))" <nul >nul 2>nul && goto py
python -c "import sys; sys.exit(sys.version_info < (3, 9))" <nul >nul 2>nul && goto python
exit /b 0
:py
py -3 "%FM_HOOK%" %1 2>nul
exit /b 0
:python
python "%FM_HOOK%" %1 2>nul
exit /b 0
