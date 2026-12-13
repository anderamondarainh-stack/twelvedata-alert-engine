@echo off
rem Relanza la demo offline (doble clic). Mata la instancia previa y arranca otra limpia.
rem Log en bin\demo.log. Abre http://localhost:8080/ cuando diga OK.
cd /d "%~dp0.."
echo Parando la demo anterior (si la hay)...
taskkill /f /im alert-engine.exe >nul 2>&1
timeout /t 1 /nobreak >nul
if not exist bin\alert-engine.exe (
  echo Compilando bin\alert-engine.exe...
  go build -o bin\alert-engine.exe . || (echo ERROR: no compila. & pause & exit /b 1)
)
echo Arrancando la demo offline...
powershell -NoProfile -Command "Start-Process -FilePath 'bin\alert-engine.exe' -ArgumentList 'demo','--offline' -WorkingDirectory '%CD%' -WindowStyle Hidden -RedirectStandardOutput 'bin\demo.log' -RedirectStandardError 'bin\demo-err.log'"
set /a n=0
:espera
timeout /t 1 /nobreak >nul
set /a n+=1
powershell -NoProfile -Command "try { $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 2 http://localhost:8080/; exit [int]($r.StatusCode -ne 200) } catch { exit 1 }"
if %errorlevel%==0 goto ok
if %n% lss 15 goto espera
echo ERROR: la demo no responde en http://localhost:8080/ . Mira bin\demo-err.log
pause
exit /b 1
:ok
echo OK: demo en marcha en http://localhost:8080/  -  recarga la pestana (F5).
timeout /t 4 >nul
