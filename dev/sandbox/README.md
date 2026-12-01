# Sandbox nhiều máy cho kith

Ba "máy" `alpha`, `bravo`, `charlie` (container Alpine chạy tailscaled thật ở chế độ TUN) cùng nằm trên một tailnet do Headscale trong cùng compose điều khiển. Không cần tài khoản Tailscale. Tên MagicDNS có dạng `<máy>.kith.internal`; `$USER` của từng máy là alice, bob, carol.

Cần Docker có `/dev/net/tun` (OrbStack, Docker Desktop hay Linux đều được).

```sh
cd dev/sandbox
./sandbox.sh up            # kith từ release `latest`, cài bằng install.sh
./sandbox.sh up --local    # kith build từ checkout này
KITH_VERSION=v0.1.0-rc.3 ./sandbox.sh up   # một release khác, kể cả bản rc

./sandbox.sh kith alpha projects create app --environments dev,prod
./sandbox.sh kith alpha secrets set API_KEY s3cret -c dev
./sandbox.sh agent alpha                   # Agent chạy nền; ./sandbox.sh logs alpha
code="$(./sandbox.sh kith alpha invite)"
./sandbox.sh kith bravo join "$code"       # chờ duyệt; mở terminal khác:
./sandbox.sh kith alpha machines approve <fingerprint> --member bob
./sandbox.sh kith alpha grants add bravo dev
./sandbox.sh agent bravo                   # từ giờ secret đổi trên alpha tự sang bravo
./sandbox.sh kith bravo self-update        # bản release có self-update (KITH_INSTALL_DIR đã đặt sẵn)

./sandbox.sh sh bravo      # shell trên một máy
./sandbox.sh status        # tailnet theo Headscale
./sandbox.sh down          # dừng, giữ state
./sandbox.sh reset         # dừng và xóa sạch (máy, khóa, tailnet)
```

Ghi chú:

- Trong container không có systemd, nên `kith agent install` thất bại (`init`/`join` chỉ cảnh báo); chạy Agent bằng `./sandbox.sh agent <máy>`.
- Lệnh hỏi xác nhận (như `machines approve` tạo Member mới) cần `-y` khi stdin không phải terminal; thiếu thì kith báo lỗi nhắc `--yes`.
- Trong container không có Secret Service nên kith cảnh báo rồi giữ khóa máy ở file 0600. Đây là hành vi đã thiết kế.
- Headscale chạy HTTPS trên cổng 443 bằng chứng chỉ tự ký (`certs/`, script tự tạo; các node tin nó qua `SSL_CERT_DIR`). Lý do: vừa dial xong mà phải dial lại thì tailscaled ép dùng TLS cổng 443, nên Headscale chỉ mở HTTP ở cổng khác sẽ làm node kẹt mỗi lần khởi động lại.
- Image được build bằng `docker buildx build` với builder của Docker context hiện tại, không qua `docker compose build`, để khỏi phụ thuộc builder buildx mặc định.
