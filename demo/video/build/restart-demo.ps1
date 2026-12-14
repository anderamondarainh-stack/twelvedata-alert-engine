# Clean offline demo on :8080 (hidden, no window). Same as demo\ARRANCAR-DEMO.bat without the console.
$repo = (Resolve-Path "$PSScriptRoot\..\..\..").Path
Get-Process alert-engine -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 800
Start-Process -FilePath "$repo\bin\alert-engine.exe" -ArgumentList 'demo','--offline' -WorkingDirectory $repo -WindowStyle Hidden -RedirectStandardOutput "$repo\bin\demo.log" -RedirectStandardError "$repo\bin\demo-err.log"
for ($i = 0; $i -lt 20; $i++) { Start-Sleep 1; try { if ((Invoke-WebRequest -UseBasicParsing -TimeoutSec 2 http://localhost:8080/).StatusCode -eq 200) { "demo up"; exit 0 } } catch {} }
"demo NOT up"; exit 1
