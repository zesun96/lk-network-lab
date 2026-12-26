@echo off
node "%~dp0open-qa.cjs" %*
if errorlevel 1 pause
