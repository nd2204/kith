# kith

Quản lý môi trường và secret cho dev, giống Doppler nhưng **phân tán**: secret được nhân bản giữa các máy tin cậy trong một mạng riêng (tailnet), không có server trung tâm. Viết bằng Go, TUI bằng Bubble Tea.

Trạng thái: **đang implement v1**. Đọc [docs/PRD.md](docs/PRD.md) trước; quyết định khó đảo ngược nằm ở [docs/adr/](docs/adr/), thuật ngữ ở [GLOSSARY.md](GLOSSARY.md), kế hoạch chuyển vet45 ở [docs/migration-vet45.md](docs/migration-vet45.md). Lộ trình nằm ở issue có nhãn `wayfinder:map`.

## Phát triển

Cần Go đúng bản ghi trong `go.mod`. kith build không dùng CGO.

```sh
go test ./...
CGO_ENABLED=0 go build -o kith ./cmd/kith
./kith version
```

Bản build tay in version `dev`; bản phát hành nạp version, commit và ngày build lúc link (`-X main.version=… -X main.commit=… -X main.date=…`).

Bố cục: `cmd/kith` là entry point, `internal/cli` là cây lệnh con (cobra). Quy ước cho mọi lệnh: stdout chỉ chứa dữ liệu người dùng yêu cầu; lỗi, cảnh báo và tiến độ ra stderr.
