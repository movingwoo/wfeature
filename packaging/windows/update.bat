@echo off
setlocal EnableExtensions DisableDelayedExpansion
set "result=1"
pushd "%~dp0" || goto done

rem Run a private copy so Windows can replace the original executable.
set "work=.wfeature-update-%RANDOM%-%RANDOM%"
mkdir "%work%" || goto leave
copy /b ".\wfeature-server.exe" "%work%\update.exe" >nul || goto cleanup
"%work%\update.exe" -update %*
set "result=%errorlevel%"

:cleanup
if exist "%work%\update.exe" del /q "%work%\update.exe"
rmdir "%work%"
:leave
popd
:done
pause
exit /b %result%
