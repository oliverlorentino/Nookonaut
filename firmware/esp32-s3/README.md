# NOOK-01 · ESP32-S3 底盘台架

R1 四轮两驱、双路 TB6612 稳压版、三枚 GY-530 和两枚碰撞开关。适用 ESP32-S3-N16R8 开发板。首次烧录用 USB 串口，断开电机电源，确认板上没有需要保留的旧程序。默认只上报，不启动车轮。未完成实车验收，禁止载手机落地运行。

Windows x64，解压到本机私有目录。把 COM5 换成 CH340 对应的端口。在 PowerShell 执行：

```powershell
py -m pip install esptool==4.8.1
py -m esptool --chip esp32s3 --port COM5 write_flash 0x0 nook-r1.bin
py -m serial.tools.miniterm COM5 115200
```

串口每半秒输出一次 JSON。按 Ctrl+] 退出。完整镜像会清空配对区，烧录前备份本机配置。不要上传 nook-pair.json 和 nook-device.bin。
