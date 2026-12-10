Add-Type -AssemblyName System.Drawing
$S = 512.0
$bmp = New-Object System.Drawing.Bitmap(512,512)
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
$g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
$g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
$g.Clear([System.Drawing.Color]::Transparent)

# dark navy -> blue gradient rounded-square background
$pad = $S * 0.04
$x = [float]$pad; $y = [float]$pad
$w = [float]($S - 2*$pad); $h = [float]($S - 2*$pad)
$r = [float]($S * 0.22); $d = $r * 2
$path = New-Object System.Drawing.Drawing2D.GraphicsPath
$path.AddArc($x, $y, $d, $d, 180, 90)
$path.AddArc(($x+$w-$d), $y, $d, $d, 270, 90)
$path.AddArc(($x+$w-$d), ($y+$h-$d), $d, $d, 0, 90)
$path.AddArc($x, ($y+$h-$d), $d, $d, 90, 90)
$path.CloseFigure()
$rect = New-Object System.Drawing.RectangleF($x, $y, $w, $h)
$grad = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
  (New-Object System.Drawing.PointF($x,$y)), (New-Object System.Drawing.PointF(($x+$w),($y+$h))),
  [System.Drawing.Color]::FromArgb(255, 13, 27, 77),   # #0D1B4D navy
  [System.Drawing.Color]::FromArgb(255, 46, 99, 255))  # #2E63FF blue
$g.FillPath($grad, $path)

# glyph gradient: cyan -> green
$glyphBrush = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
  (New-Object System.Drawing.PointF([float]($S*0.30),[float]($S*0.30))),
  (New-Object System.Drawing.PointF([float]($S*0.70),[float]($S*0.70))),
  [System.Drawing.Color]::FromArgb(255, 34, 211, 238),   # #22D3EE cyan
  [System.Drawing.Color]::FromArgb(255, 52, 211, 153))   # #34D399 green

$cx = $S/2.0; $cy = $S/2.0
$ringR = [float]($S * 0.175)
$lw = [float]($S * 0.075)
$pen = New-Object System.Drawing.Pen($glyphBrush, $lw)
$pen.StartCap = [System.Drawing.Drawing2D.LineCap]::Round
$pen.EndCap = [System.Drawing.Drawing2D.LineCap]::Round

# hollow ring
$g.DrawEllipse($pen, [float]($cx-$ringR), [float]($cy-$ringR), 2*$ringR, 2*$ringR)
# 3 spokes: up, down-left, down-right (avoid X look)
$g.DrawLine($pen, [float]$cx, [float]$cy, [float]$cx, [float]($cy-$S*0.36))
$g.DrawLine($pen, [float]$cx, [float]$cy, [float]($cx-$S*0.31), [float]($cy+$S*0.18))
$g.DrawLine($pen, [float]$cx, [float]$cy, [float]($cx+$S*0.31), [float]($cy+$S*0.18))

$pen.Dispose(); $glyphBrush.Dispose(); $grad.Dispose(); $path.Dispose(); $g.Dispose()

# preview 256
$prev = New-Object System.Drawing.Bitmap(256,256)
$pg = [System.Drawing.Graphics]::FromImage($prev)
$pg.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
$pg.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
$pg.DrawImage($bmp, 0,0,256,256)
$pg.Dispose()
$prev.Save("C:/Users/Administrator/AppData/Local/Temp/ftr_icon_256.png",[System.Drawing.Imaging.ImageFormat]::Png)
$prev.Dispose()

function Get-IcoBlob([int]$sz) {
  $tb = New-Object System.Drawing.Bitmap($sz,$sz)
  $tg = [System.Drawing.Graphics]::FromImage($tb)
  $tg.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
  $tg.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
  $tg.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
  $tg.Clear([System.Drawing.Color]::Transparent)
  $tg.DrawImage($bmp, 0,0,$sz,$sz)
  $tg.Dispose()
  $r2 = New-Object System.Drawing.Rectangle(0,0,$sz,$sz)
  $data = $tb.LockBits($r2,[System.Drawing.Imaging.ImageLockMode]::ReadOnly,[System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
  $stride = [int]$data.Stride
  if ($stride -lt 0) { $stride = -$stride }
  $pixels = New-Object byte[] ($stride * $sz)
  [System.Runtime.InteropServices.Marshal]::Copy($data.Scan0, $pixels, 0, $pixels.Length)
  $tb.UnlockBits($data)
  $tb.Dispose()
  $andStride = [int][Math]::Ceiling($sz/8.0)
  $andStride = (($andStride + 3) -band -4)
  $ms = New-Object System.IO.MemoryStream
  $bw = New-Object System.IO.BinaryWriter($ms)
  $bw.Write([uint32]40); $bw.Write([int32]$sz); $bw.Write([int32]($sz*2))
  $bw.Write([uint16]1); $bw.Write([uint16]32); $bw.Write([uint32]0)
  $bw.Write([uint32]($stride*$sz + $andStride*$sz)); $bw.Write([int32]0); $bw.Write([int32]0)
  $bw.Write([uint32]0); $bw.Write([uint32]0)
  for ($yy=0; $yy -lt $sz; $yy++) { $src = ($sz-1-$yy) * $stride; $bw.Write($pixels, $src, $stride) }
  $zero = New-Object byte[] $andStride
  for ($yy=0; $yy -lt $sz; $yy++) { $bw.Write($zero) }
  $bw.Flush(); $out = $ms.ToArray(); $bw.Dispose(); $ms.Dispose(); return $out
}

$sizes = @(32,48,64,128,256,16,24)
$blobs = New-Object System.Collections.ArrayList
foreach ($s in $sizes) { [void]$blobs.Add((Get-IcoBlob $s)) }
$count = $sizes.Count
$headerSize = 6 + 16*$count
$ico = New-Object System.IO.MemoryStream
$iw = New-Object System.IO.BinaryWriter($ico)
$iw.Write([uint16]0); $iw.Write([uint16]1); $iw.Write([uint16]$count)
$offset = $headerSize
for ($i=0; $i -lt $count; $i++) {
  $s = $sizes[$i]
  if ($s -ge 256) { $iw.Write([byte]0); $iw.Write([byte]0) }
  else { $iw.Write([byte]$s); $iw.Write([byte]$s) }
  $iw.Write([byte]0); $iw.Write([byte]0)
  $iw.Write([uint16]1); $iw.Write([uint16]32)
  $b = $blobs[$i]
  $iw.Write([uint32]$b.Length); $iw.Write([uint32]$offset); $offset += $b.Length
}
foreach ($b in $blobs) { $iw.Write($b, 0, [int]$b.Length) }
$iw.Flush()
[System.IO.File]::WriteAllBytes("C:/Users/Administrator/AppData/Local/Temp/ftr_icon.ico", $ico.ToArray())
$iw.Dispose(); $ico.Dispose()
$bmp.Dispose()
Write-Output ("ICO written: {0} bytes" -f (Get-Item 'C:/Users/Administrator/AppData/Local/Temp/ftr_icon.ico').Length)
