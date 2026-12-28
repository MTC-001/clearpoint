@echo off
setlocal
REM Double-click entry: one-click start for ClearPoint devnet stack
pushd "%~dp0"
set "BASH=C:\Program Files\Git\bin\bash.exe"
if not exist "%BASH%" set "BASH=C:\Users\86181\tools\mingit\usr\bin\bash.exe"
if not exist "%BASH%" set "BASH=C:\Users\86181\tools\mingit\bin\bash.exe"
if not exist "%BASH%" set "BASH=%LOCALAPPDATA%\Programs\Kimi Code\resources\windows-bash\usr\bin\bash.exe"
if not exist "%BASH%" (
  echo [ERROR] bash.exe not found. Please run scripts\start-all.sh from Git Bash instead.
  popd
  pause
  exit /b 1
)
"%BASH%" scripts/start-all.sh %*
set "RC=%ERRORLEVEL%"
popd
echo.
if not "%RC%"=="0" echo [FAILED] start-all.sh exited with code %RC%
pause
exit /b %RC%
