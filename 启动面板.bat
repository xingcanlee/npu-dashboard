@echo off
setlocal enableextensions
title NPU Dashboard (127.0.0.1:8765)

rem ============================================================
rem  NPU 巡检面板（只读）启动器 —— 可整目录拷贝给同事使用
rem  依赖：Python 3（命令 py / python 任一可用）+ 系统自带 ssh
rem  本文件自动定位同目录下的 npu_dashboard.py，无需改路径
rem ============================================================

set "PORT=8765"
set "DIR=%~dp0"
set "SCRIPT=%DIR%npu_dashboard.py"
set "URL=http://127.0.0.1:%PORT%/"

if not exist "%SCRIPT%" (
    echo [ERROR] 未找到 %SCRIPT%
    echo         请把本 bat 与 npu_dashboard.py 放在同一目录下。
    pause
    exit /b 1
)

rem --- locate python (prefer the py launcher) ---
set "PY="
where py >nul 2>&1 && set "PY=py -3"
if not defined PY ( where python >nul 2>&1 && set "PY=python" )
if not defined PY ( where python3 >nul 2>&1 && set "PY=python3" )
if not defined PY (
    echo [ERROR] 未找到 Python，请先安装 Python 3 并勾选 "Add Python to PATH"。
    pause
    exit /b 1
)

rem --- already running? just open the page ---
netstat -ano | findstr ":%PORT%" | findstr "LISTENING" >nul 2>&1
if not errorlevel 1 (
    echo Service already running. Opening %URL% ...
    rundll32 url.dll,FileProtocolHandler %URL%
    timeout /t 2 >nul
    exit /b
)

echo Starting NPU dashboard on %URL% ...
echo Close this window to STOP the service.
echo.

rem --- open browser ~2s later, once the server is up ---
start "" cmd /c "ping -n 3 127.0.0.1 >nul & rundll32 url.dll,FileProtocolHandler %URL%"

cd /d "%DIR%"
%PY% "%SCRIPT%" %PORT%

echo.
echo Service stopped.
pause
