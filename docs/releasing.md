# Phát hành kith

Quy trình theo [PRD mục 17](PRD.md#17-cài-đặt-phát-hành-nâng-cấp) và [ADR 0007](adr/0007-ky-release-bang-minisign-hai-khoa-ghim.md). Mọi bước chạy trên GitHub Actions ([`.github/workflows/release.yml`](../.github/workflows/release.yml)); trên máy chỉ cần viết ghi chú phát hành và gắn tag.

## Phát hành một bản

1. Viết `docs/releases/vX.Y.Z.md` bằng tiếng Anh: một đoạn tóm tắt viết tay. Nếu bản này đổi giao thức hoặc định dạng thì **bắt buộc** có mục `## Compatibility`: ghi minor giao thức mới, `format` mới, và có nên chạy `kith projects upgrade` không. Các bản `vX.Y.Z-rc.N` dùng chung file của `vX.Y.Z`. Merge file vào `main`.
2. Gắn tag trên commit của `main` rồi đẩy lên:

   ```sh
   git tag v0.1.0-rc.1 && git push origin v0.1.0-rc.1
   ```

   Tag stable thường gắn đúng commit của bản rc cuối. Workflow chỉ cho goreleaser đúng tag vừa đẩy (`GORELEASER_CURRENT_TAG`), và changelog của bản stable tính từ bản stable trước nó (bản đầu tiên thì từ commit đầu), không từ bản rc.

3. Workflow lần lượt:
   - từ chối tag không có dạng `vX.Y.Z` hoặc `vX.Y.Z-rc.N`, và từ chối nếu thiếu file ghi chú;
   - chạy `go test ./...`;
   - goreleaser build năm bản (PRD 17.1), tạo archive, `checksums.txt`, rồi ký `checksums.txt` bằng key đang dùng (trusted comment `kith <tag>`). Kết quả là một release **nháp**, ghi chú gồm file ở bước 1 cộng changelog tự sinh, nhóm theo prefix commit (`feat`, `fix`, còn lại);
   - kiểm bản nháp: `TestDist` xác minh chữ ký bằng `release.Pinned`, checksum từng archive, trusted comment; rồi `install.sh` cài từ bản nháp, kiểm cả chữ ký bằng minisign thật;
   - công bố: tag `-rc.N` thành prerelease, `latest` không trỏ vào; tag stable thành `latest`;
   - cài lại bản vừa công bố trên ubuntu, macOS và Windows, đúng như người dùng làm.

Bước kiểm thất bại thì release nằm lại dạng nháp: xem log, xóa bản nháp trên GitHub, sửa, rồi gắn lại tag.

Changelog tự sinh lấy nguyên tiêu đề commit, nên chỉ ra tiếng Anh khi tiêu đề commit viết bằng tiếng Anh.

## Khóa ký (minisign)

Có hai cặp khóa. Public key của cả hai được ghim ở ba chỗ, và test `TestScriptsPinTheBinarysKeys` giữ cho chúng khớp nhau:

- `internal/release/release.go` (`Pinned`), trong mọi binary;
- `scripts/install.sh` (`KEY_ACTIVE`, `KEY_BACKUP`);
- `scripts/install.ps1` (`$KithKeyActive`, `$KithKeyBackup`).

| Khóa | Private key ở đâu | Dùng khi |
|---|---|---|
| Đang dùng | Secret `MINISIGN_SECRET_KEY` của repo, không đặt mật khẩu (secret của Actions đã là lớp bảo vệ) | Ký mọi release |
| Dự phòng | Offline, có mật khẩu, không bao giờ vào CI | Chỉ để ký release ghim cặp khóa mới |

### Tạo khóa lần đầu (chủ repo làm tay)

Cần cài `minisign` (`brew install minisign`) và `gh` đã đăng nhập vào repo.

```sh
# 1. Key đang dùng: không mật khẩu (-W), vì CI phải ký không cần người.
minisign -G -W -p kith-active.pub -s kith-active.key
gh secret set MINISIGN_SECRET_KEY -R nd2204/kith < kith-active.key
rm -P kith-active.key   # bản duy nhất giờ nằm trong secret của Actions

# 2. Key dự phòng: có mật khẩu, cất offline (USB mã hóa, kho mật khẩu offline...).
minisign -G -p kith-backup.pub -s kith-backup.key
#    chuyển kith-backup.key và mật khẩu ra chỗ offline, rồi xóa bản trên máy

# 3. Ghim: dòng thứ hai của mỗi file .pub vào ba chỗ ở trên, mở PR.
tail -n 1 kith-active.pub kith-backup.pub
```

Mất bản `kith-active.key` trên máy cũng không sao: secret vẫn ký được, và khi cần thay key thì đã có key dự phòng.

### Key đang dùng bị lộ hoặc mất

1. Xóa secret `MINISIGN_SECRET_KEY` nếu nghi bị lộ.
2. Tạo cặp mới: một key đang dùng mới, và nên tạo luôn một key dự phòng mới.
3. Mở PR thay public key ở ba chỗ ghim, merge.
4. Ký bản release đó bằng **key dự phòng cũ**: build ở chế độ nháp như thường, nhưng trên máy offline ký lại `checksums.txt`:

   ```sh
   minisign -S -s kith-backup.key -t "kith vX.Y.Z" -m checksums.txt -x checksums.txt.minisig
   ```

   rồi thay asset `checksums.txt.minisig` của bản nháp và công bố bằng tay (`gh release edit vX.Y.Z --draft=false --latest`). Binary cũ chấp nhận bản này vì key dự phòng cũ nằm trong danh sách ghim của chúng; từ bản này trở đi binary chỉ tin cặp mới.
5. Nạp key đang dùng mới vào `MINISIGN_SECRET_KEY`.

Mất cả hai key thì binary đã cài không còn tự nâng cấp an toàn được nữa: người dùng cài lại bằng `install.sh`/`install.ps1`.

## Biến môi trường của script cài

| Biến | Script | Ý nghĩa |
|---|---|---|
| `KITH_INSTALL_DIR` | cả hai | Thư mục cài, mặc định `~/.local/bin` hoặc `%LOCALAPPDATA%\Programs\kith` |
| `KITH_RELEASES_URL` | cả hai | Gốc của các release, mặc định `https://github.com/nd2204/kith/releases`. Đặt khi dùng mirror; test và CI dùng nó để cài từ `dist/` |

`kith self-update` và việc Agent kiểm tra bản mới đọc cùng `KITH_RELEASES_URL` và `KITH_INSTALL_DIR` ([PRD 17.4](PRD.md#174-nâng-cấp)), nên một mirror có cùng bố cục `download/<tag>/` và `latest/download/` là đủ cho cả ba.

## Agent

Script cài khởi động lại Agent nếu `kith agent install` đã đăng ký nó, và chỉ khi nó đang chạy. Tên service mà `kith agent install` phải dùng:

- macOS: LaunchAgent label `com.github.nd2204.kith.agent` (`launchctl kickstart -k gui/<uid>/…`)
- Linux: unit `systemd --user` tên `kith-agent.service` (`systemctl --user try-restart`)
- Windows: Scheduled Task tên `kith-agent` (dừng trước khi thay exe, chạy lại sau đó)
