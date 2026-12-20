@echo off
rem Alcove.exe is a window program, which a prompt does not wait for; a script does.
"%~dp0Alcove.exe" --host %*
exit /b %errorlevel%
