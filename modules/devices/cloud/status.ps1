$ErrorActionPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
function Metric($name, $value) {
  if ($null -ne $value) { [Console]::WriteLine("clara.status.$name=$value") }
}
[Console]::WriteLine()
Metric os windows
Metric hostname ([Environment]::MachineName)
$arch = $env:PROCESSOR_ARCHITEW6432
if (!$arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
Metric arch $arch
$computer = Get-CimInstance Win32_ComputerSystem
Metric cpus $computer.NumberOfLogicalProcessors
Metric memory_bytes $computer.TotalPhysicalMemory
Metric memory_available (Get-CimInstance Win32_PerfFormattedData_PerfOS_Memory).AvailableBytes
Metric cpu_percent (Get-CimInstance Win32_PerfFormattedData_PerfOS_Processor -Filter "Name='_Total'").PercentProcessorTime
$drive = [IO.DriveInfo]::new([IO.Path]::GetPathRoot($HOME))
Metric volume $drive.Name
Metric disk_bytes $drive.TotalSize
if ($drive.IsReady) { Metric disk_used ($drive.TotalSize - $drive.TotalFreeSpace) }
