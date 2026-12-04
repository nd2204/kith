# kith

Quản lý môi trường và secret cho dev, giống Doppler nhưng **phân tán**: secret được nhân bản giữa các máy tin cậy trong một mạng riêng (tailnet), không có server trung tâm. Viết bằng Go, TUI bằng Bubble Tea.

Trạng thái: **đang implement v1**. Đọc [docs/PRD.md](docs/PRD.md) trước; quyết định khó đảo ngược nằm ở [docs/adr/](docs/adr/), thuật ngữ ở [GLOSSARY.md](GLOSSARY.md), kế hoạch chuyển vet45 ở [docs/migration-vet45.md](docs/migration-vet45.md). Lộ trình nằm ở issue có nhãn `wayfinder:map`.

## Cài đặt

macOS và Linux (cài vào `~/.local/bin`, không cần sudo):

```sh
curl -fsSL https://github.com/nd2204/kith/releases/latest/download/install.sh | sh
```

Windows (cài vào `%LOCALAPPDATA%\Programs\kith`, không cần admin):

```powershell
irm https://github.com/nd2204/kith/releases/latest/download/install.ps1 | iex
```

Script luôn kiểm SHA-256, và kiểm thêm chữ ký minisign nếu máy có `minisign`. Ghim một bản: `sh -s -- --version vX.Y.Z`. Cách phát hành: [docs/releasing.md](docs/releasing.md).

## TUI

Gõ `kith` không kèm tham số trong terminal để mở TUI. Ở đó có thể xem và sửa secret của một Config, giải Conflict, xem lịch sử và rollback, cấp Grant, tạo và thu hồi Invite (`i` ở tab Machines), duyệt máy xin join, và chạy Named command trong session nhúng mà không phải thoát TUI. Máy chưa có Project mở `kith` là thấy màn hình dán mã Invite để join. Mỗi thao tác trong TUI ghi đúng Change như lệnh CLI tương ứng. Phím: [PRD mục 15](docs/PRD.md#15-tui).

## Phát triển

Cần Go đúng bản ghi trong `go.mod`. kith build không dùng CGO.

```sh
go test ./...
CGO_ENABLED=0 go build -o kith ./cmd/kith
./kith version
```

Bản build tay in version `dev`; bản phát hành nạp version, commit và ngày build lúc link (`-X main.version=… -X main.commit=… -X main.date=…`).

Bố cục: `cmd/kith` là entry point, `internal/cli` là cây lệnh con (cobra). Quy ước cho mọi lệnh: stdout chỉ chứa dữ liệu người dùng yêu cầu; lỗi, cảnh báo và tiến độ ra stderr.
