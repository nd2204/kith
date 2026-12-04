# Sandbox nhiều máy cho kith

Ba "máy" `alpha`, `bravo`, `charlie` (container Alpine chạy tailscaled thật ở chế độ TUN) cùng nằm trên một tailnet do Headscale trong cùng compose điều khiển. Không cần tài khoản Tailscale. Tên MagicDNS có dạng `<máy>.kith.internal`; `$USER` của từng máy là alice, bob, carol.

Cạnh đó là một stack app thật để dùng kith như ngoài đời: app `shop` (ghi chú, Go, backend phục vụ luôn frontend), một Postgres dùng chung và một API thanh toán giả `payments`. App chạy trên từng máy bằng `kith run`, nên mọi secret của nó đi qua kith.

Cần Docker có `/dev/net/tun` (OrbStack, Docker Desktop hay Linux đều được).

## Bắt đầu nhanh

```sh
cd dev/sandbox
./sandbox.sh up --local    # kith build từ checkout này; bỏ --local để lấy release `latest`
./sandbox.sh demo          # dựng Project shop trên ba máy và chạy app
```

Sau `demo`:

| Máy | Vai | Member | Grant | App |
|---|---|---|---|---|
| alpha | laptop của Admin | alice | `dev`, `dev_bob`, `prod` | http://localhost:8081, Config `dev` |
| bravo | laptop dev | bob | `dev`, `dev_bob` | http://localhost:8082, Branch config `dev_bob` |
| charlie | server | ops | chỉ `prod` | http://localhost:8083, Config `prod` |

Trang của app hiện máy, Config, Environment, banner, và trạng thái từng phụ thuộc (database, payments, session). Trang tự làm mới mỗi 5 giây. Ghi chú tạo trên một máy dev cũng hiện trên máy dev kia (cùng database `app_dev`), nhưng không hiện trên charlie (`app_prod`).

Các kịch bản để thử, mỗi bước có kỳ vọng: [SCENARIOS.md](SCENARIOS.md).

## App `shop` và secret của nó

`/srv/shop/kith.yaml` trên mỗi máy (nguồn: [`shop/kith.yaml`](shop/kith.yaml)) khai báo `requires` và các Named command:

| Lệnh | Làm gì | Để thử |
|---|---|---|
| `serve` | app, `mount: json`; chạy trên terminal thì nhận phím `s` trạng thái, `r` đọc lại banner, `q` thoát | session chạy lâu, gõ phím vào session |
| `migrate`, `seed` | tạo bảng, thêm ghi chú mẫu, rồi tự thoát | session kết thúc `exit 0` |
| `backup` | đọc service account từ Secret file `.secrets/backup-sa.json` (key `BACKUP_SERVICE_ACCOUNT`), tải lên giả trong 10 giây | Secret file chỉ có lúc lệnh chạy |
| `deploy` | kiểm phụ thuộc rồi giả vờ phát hành; `environments: [prod]` | lệnh mờ trên Config dev |

Làm như một dev trên laptop: `./sandbox.sh open alpha` mở shell ở `/srv/shop`, gõ `kith` rồi `r` (kịch bản 0 trong [SCENARIOS.md](SCENARIOS.md)).

| Key | App dùng để | Đọc từ |
|---|---|---|
| `DB_PASSWORD` | mật khẩu user Postgres | qua `DATABASE_URL` |
| `DATABASE_URL` | `postgres://app_dev:${DB_PASSWORD}@postgres:5432/app_dev?sslmode=disable` | env |
| `SESSION_SECRET` | ký cookie khách (`visitor`); đổi secret thì khách thành khách mới | env |
| `PAYMENTS_API_KEY` | gọi `payments`; key cũ bị từ chối ngay khi xoay ở nguồn | env |
| `PUBLIC_BANNER` | dòng chữ đầu trang, như cấu hình công khai của frontend | file `$KITH_MOUNT` |
| `BACKUP_SERVICE_ACCOUNT` | service account (JSON giả) của lệnh `backup` | Secret file `.secrets/backup-sa.json` |

Mật khẩu ban đầu nằm trong [`postgres-init.sql`](postgres-init.sql) (`dev-db-1`, `prod-db-1`), key ban đầu của `payments` là `pk_dev_sandbox_1`, `pk_prod_sandbox_1`; `demo` đặt đúng các giá trị đó vào kith.

`kith run` đọc secret lúc khởi động, nên app chỉ thấy giá trị mới khi chạy lại: `./sandbox.sh app <máy>`. Sửa code app (`shop/`) thì chạy lại `./sandbox.sh up --local` (hoặc `up`) để build lại image. App luôn build từ checkout này, kể cả khi kith lấy từ release.

## Lệnh

```sh
./sandbox.sh up [--local]                  # build image, khởi động mọi thứ
KITH_VERSION=v0.1.0-rc.3 ./sandbox.sh up   # kith từ một release khác, kể cả bản rc
./sandbox.sh demo                          # dựng Project shop; chạy lại khi đã có thì không làm gì

./sandbox.sh kith alpha secrets -p shop -c dev   # chạy kith trên một máy
./sandbox.sh app bravo                     # (khởi động lại) app trên một máy
./sandbox.sh logs bravo                    # log Agent; `logs bravo app` cho log app
./sandbox.sh agent bravo                   # khởi động lại Agent
./sandbox.sh offline bravo                 # tắt Agent và giữ tắt (mô phỏng mất mạng)
./sandbox.sh online bravo                  # cho Agent chạy lại

./sandbox.sh db-password dev dev-db-2      # đổi mật khẩu user app_dev trong Postgres
./sandbox.sh payments rotate dev           # xoay key của tài khoản dev ở nguồn, in key mới
./sandbox.sh payments keys                 # các key payments đang nhận

./sandbox.sh open alpha    # shell ở /srv/shop với $USER của máy, như terminal của dev
./sandbox.sh tui alpha     # TUI của kith, mở từ /srv/shop
./sandbox.sh stop alpha    # dừng app chạy nền, để chạy nó từ TUI
./sandbox.sh backup-sa dev # một service account giả cho BACKUP_SERVICE_ACCOUNT
./sandbox.sh sh bravo      # shell trên một máy
./sandbox.sh status        # tailnet theo Headscale
./sandbox.sh down          # dừng, giữ state
./sandbox.sh reset         # dừng và xóa sạch (máy, khóa, tailnet, database, key payments)
```

Tự làm từ đầu thay vì `demo` (ví dụ với Project `app`):

```sh
./sandbox.sh kith alpha projects create app --environments dev,prod
./sandbox.sh kith alpha secrets set API_KEY s3cret -c dev
code="$(./sandbox.sh kith alpha invite)"
./sandbox.sh kith bravo join "$code"       # chờ duyệt; mở terminal khác:
./sandbox.sh kith alpha machines approve <fingerprint> --member bob
./sandbox.sh kith alpha grants add bravo dev
./sandbox.sh kith bravo self-update        # bản release có self-update (KITH_INSTALL_DIR đã đặt sẵn)
```

## Ghi chú

- Agent tự chạy: khi máy đã là kith Machine (có `machine.json`), `node.sh` giữ `kith agent` chạy nền, kể cả sau `down`/`up` hay container khởi động lại. Log ở `/root/agent.log`. App thì không tự chạy lại; chạy `./sandbox.sh app <máy>`.
- `kith join` được duyệt thì nudge Agent của máy mới, nên Agent biết Project và đồng bộ ngay. Với kith cũ hơn v0.3.1 (`KITH_VERSION=v0.3.0`), Agent chỉ đồng bộ Project mới ở vòng định kỳ (5 phút): chạy `./sandbox.sh agent <máy>` sau khi join.
- bravo và charlie chỉ join qua alpha, nên lúc đầu chỉ biết địa chỉ của alpha; mỗi lần đồng bộ với alpha, Agent nghe địa chỉ của máy kia rồi đồng bộ thẳng với nó (log Agent: `alpha says charlie is at …`). Sau `demo`, `machines list -p shop` trên bravo thấy charlie `online` và ngược lại. Với kith cũ hơn v0.4.0, hai máy thấy nhau `offline` và Change giữa chúng chỉ đi vòng qua alpha.
- Trong container không có systemd, nên `kith agent install` thất bại (`init`/`join` chỉ cảnh báo); Agent do `node.sh` chạy.
- Lệnh hỏi xác nhận (như `machines approve` tạo Member mới) cần `-y` khi stdin không phải terminal; thiếu thì kith báo lỗi nhắc `--yes`.
- Trong container không có Secret Service nên kith cảnh báo rồi giữ khóa máy ở file 0600. Đây là hành vi đã thiết kế.
- `offline` chỉ tắt Agent: không máy nào kết nối tới được máy đó, và nó không tự đồng bộ. Lệnh có `--sync` hay `kith sync` chạy trên máy đó vẫn kết nối ra ngoài được.
- Headscale chạy HTTPS trên cổng 443 bằng chứng chỉ tự ký (`certs/`, script tự tạo; các node tin nó qua `SSL_CERT_DIR`). Lý do: vừa dial xong mà phải dial lại thì tailscaled ép dùng TLS cổng 443, nên Headscale chỉ mở HTTP ở cổng khác sẽ làm node kẹt mỗi lần khởi động lại.
- Image được build bằng `docker buildx build` với builder của Docker context hiện tại, không qua `docker compose build`, để khỏi phụ thuộc builder buildx mặc định. `payments` dùng chung image với các máy, chạy `/srv/shop/shop payments`.
- `shop/` là một Go module riêng (driver Postgres `pgx`), nên không vào `go.mod` của kith và `go test ./...` ở gốc repo không quét tới.
