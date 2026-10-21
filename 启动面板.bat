@echo off
setlocal enableextensions
rem ============================================================
rem  NPU dashboard launcher (windowless).
rem  Starts the server WITHOUT a console window (tray icon mode)
rem  and opens the browser once the server answers.
rem  If it is already running, this just opens the page.
rem  Requires: Python 3 (py launcher or on PATH), pystray + pillow
rem  for the tray icon: pip install pystray pillow
rem ============================================================

set "PORT=8765"
set "DIR=%~dp0"
set "SCRIPT=%DIR%npu_dashboard.py"
set "URL=http://127.0.0.1:%PORT%/"

if not exist "%SCRIPT%" (
    echo [ERROR] npu_dashboard.py not found next to this bat.
    pause
    exit /b 1
)

rem --- already running? just open the page ---
netstat -ano | findstr ":%PORT%" | findstr "LISTENING" >nul 2>&1
if not errorlevel 1 (
    start "" %URL%
    exit /b 0
)

rem --- locate python: prefer the py launcher, then python on PATH ---
set "PYEXE="
for /f "delims=" %%P in ('py -3 -c "import sys;print(sys.executable)" 2^>nul') do if not defined PYEXE set "PYEXE=%%P"
if not defined PYEXE (
    for /f "delims=" %%P in ('python -c "import sys;print(sys.executable)" 2^>nul') do if not defined PYEXE set "PYEXE=%%P"
)
if not defined PYEXE (
    echo [ERROR] Python 3 not found. Install Python 3 and enable "Add to PATH".
    pause
    exit /b 1
)

rem --- prefer windowless pythonw (tray mode, no black console window) ---
for %%E in ("%PYEXE%") do set "PYDIR=%%~dpE"
set "LAUNCH=%PYEXE%"
if exist "%PYDIR%pythonw.exe" set "LAUNCH=%PYDIR%pythonw.exe"

rem --- start hidden; a hidden helper opens the browser once the server answers ---
start "" "%LAUNCH%" "%SCRIPT%" %PORT%
start "" powershell -NoProfile -WindowStyle Hidden -Command "for($i=0;$i -lt 30;$i++){try{Invoke-WebRequest -UseBasicParsing -TimeoutSec 1 '%URL%'|Out-Null;break}catch{Start-Sleep -Milliseconds 500}};Start-Process '%URL%'"
exit /b 0
