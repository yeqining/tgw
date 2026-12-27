# 只在侧车测试子进程使用。代理夹具需要自行设置指向回环的代理和例外。
# 继承宿主的 NO_PROXY 会让 SDK 默认客户端的对照请求也绕过假代理。
function Invoke-WorkbenchPytest([string]$Interpreter, [string[]]$TestArgs) {
  $saved = [Collections.Generic.Dictionary[string,string]]::new()
  foreach ($name in 'HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY', 'NO_PROXY', 'http_proxy', 'https_proxy', 'all_proxy', 'no_proxy') {
    $value = [Environment]::GetEnvironmentVariable($name)
    if ($null -ne $value) {
      $saved[$name] = $value
      [Environment]::SetEnvironmentVariable($name, $null)
    }
  }
  try {
    & $Interpreter -m pytest -q @TestArgs
  } finally {
    foreach ($name in $saved.Keys) {
      [Environment]::SetEnvironmentVariable($name, $saved[$name])
    }
  }
}
