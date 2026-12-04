# kith v1: PRD

Spec đủ để giao đi implement kith v1. Tài liệu này gom các quyết định đã chốt trên [lộ trình kith v1](https://github.com/nd2204/kith/issues/1) thành một chỗ. Lý do của từng quyết định nằm ở ticket và ADR được dẫn ở cuối mỗi mục; khi PRD và nguồn lệch nhau thì ADR thắng, rồi tới comment kết luận của ticket, và PRD phải được sửa lại.

Thuật ngữ viết hoa (Project, Config, Machine, Change…) theo đúng nghĩa trong [GLOSSARY.md](../GLOSSARY.md). Tài liệu viết tiếng Việt; tên lệnh, cờ, thông báo và giao diện của kith là tiếng Anh.

Kế hoạch chuyển vet45 từ tool cũ nằm ở file riêng: [migration-vet45.md](./migration-vet45.md).

---

## 1. Vấn đề

Dev cần secret (URL database, API key, khóa ký app) trên nhiều máy và trong nhiều repo. Hiện có hai cách, và cả hai đều không vừa:

- **File `.env` trong thư mục**, như tool cũ `vet45_env` (Dart): secret nằm rải rác ở `.vet45/profiles/<profile>/<env>.env`, chia sẻ giữa các worktree bằng symlink, chép tay giữa các máy, không có lịch sử, không thu hồi được từng máy, và dễ lỡ commit.
- **Dịch vụ tập trung kiểu Doppler**: UX tốt (`setup`, `run -- <cmd>`, Branch config, tham chiếu), nhưng mọi secret nằm trên server của bên thứ ba, cần mạng để đọc, và tốn tiền theo user.

kith giữ UX của Doppler nhưng bỏ server: secret được nhân bản trực tiếp giữa các máy tin cậy trong một mạng riêng có sẵn (Tailscale hoặc Headscale), mã hóa end-to-end tới từng máy được cấp quyền, và luôn đọc được từ bản sao cục bộ kể cả khi offline.

## 2. Mục tiêu

1. **Không còn `.env` trong repo.** Secret được inject vào lệnh lúc chạy bằng `kith run`. Công cụ cần file thì có file tạm, sống đúng bằng vòng đời lệnh.
2. **Không có server trung tâm.** Machine nhân bản với nhau qua tailnet có sẵn. kith không tự xây mesh, không làm NAT traversal, không có relay.
3. **Máy chỉ nhận Config được cấp.** Không phải máy nào cũng giữ secret prod. Quyền được thực thi bằng mã hóa, không bằng policy mạng.
4. **Local-first.** Đọc và ghi luôn chạy trên bản sao cục bộ, kể cả offline. Thay đổi đồng thời được gộp theo từng key; xung đột hiển thị nhưng không bao giờ chặn `run`.
5. **UX quen thuộc như Doppler**: Project, Environment, Config, Branch config, tham chiếu `${...}`, `run`, `secrets get/set`, `download`.
6. **Cài một dòng, không cần Go.** Binary static cho macOS, Linux, Windows; release có chữ ký.
7. **Thay hẳn `vet45_env`** cho vet45, khách hàng đầu tiên. Dùng chung được cho mọi repo khác.

## 3. Không phải mục tiêu (v1)

- Server lưu secret tập trung, kể cả tự host.
- Tự xây lớp mạng: mesh, NAT traversal, relay qua máy không có Grant. Lớp vận chuyển cắm được đầy đủ (NetBird, ZeroTier…).
- Runner CI ephemeral làm Machine; tích hợp đẩy secret sẵn có kiểu Doppler integrations.
- Grant chỉ đọc; duyệt máy không người; M-of-N Admin.
- Compaction log, purge giá trị, xóa thật Config hay Project.
- Kênh phân phối ngoài `install.sh`/`install.ps1` (Homebrew, Scoop, apt/rpm); codesign và notarize trên macOS.
- Các tính năng riêng của vet45 trong tool cũ: `supabase link`/delegate, `admin create|grant`, đồng bộ env lên Railway, `preActions`, `requireDoctorTargets`, `requireRailwayEnvironment`. kith chỉ quản lý môi trường.
- Nguồn giá trị động (kiểu `supabase status`), template `{{…}}` trong lệnh, khái niệm profile hay workspace.

## 4. Người dùng và kịch bản

| Ai | Cần gì |
|---|---|
| **Dev một mình, nhiều máy** (người dùng vet45 hiện nay) | Laptop, desktop và Mac build cùng thấy secret mới; laptop không giữ secret prod nếu không cần. |
| **Team nhỏ** | Admin cấp Config cho từng máy của từng người; thu hồi khi người rời đi hoặc mất máy. |
| **Máy dùng chung trong tailnet** (Mac build văn phòng, runner tự host) | Là Machine bình thường, thuộc một Member đặt tên theo vai trò (`ci`, `build-mac`). |
| **CI và nền tảng deploy ngoài tailnet** (CircleCI, Railway) | Không biết tới kith. Nhận secret do một Machine tin cậy xuất một chiều vào secret store của nền tảng. |

Kịch bản chính:

- Đứng trong thư mục app, chạy `kith run debug`: Named command `debug` chạy với secret của Active config, Flutter đọc `$KITH_MOUNT`.
- Sửa `DATABASE_URL` trên laptop lúc offline; về mạng thì desktop nhận được trong vài giây.
- Hai máy cùng sửa một key lúc offline: cả hai vẫn chạy được, TUI hiện Conflict, người dùng chọn giá trị đúng.
- Mất laptop: Admin gỡ Machine đó (`lost`), data key được xoay, mọi key nó từng giữ bị gắn cờ cần xoay.
- Mua máy mới: `kith join <invite>`, Admin duyệt với "cấp cùng Grant với Machine cũ".
- Đẩy Config `production` lên Railway: chạy Named command `railway:sync-env` nối `secrets download` vào CLI của Railway.

## 5. Mô hình dữ liệu

### 5.1 Project, Environment, Config

- **Project** gom mọi Environment của một sản phẩm. Mỗi app trong monorepo là một Project riêng; giá trị dùng chung nằm ở một Project chung. Tên Project là slug, không đổi được. Ngoài tên, Project có id riêng 128 bit, nằm trong header Change. Id gắn với khóa Machine sáng lập: `id = SHA-256("kith/project-id/v1" ‖ public key Ed25519 của máy sáng lập ‖ salt ngẫu nhiên 16 byte)[:16]`, salt nằm trong Change khởi đầu. Nhờ vậy không ai khác dựng được Change khởi đầu thứ hai cho cùng id (mục 12.4). Slug chỉ duy nhất theo những gì một máy biết: máy đã biết một Project trùng slug thì `projects create` và `join` từ chối.
- **Environment** là một giai đoạn triển khai (`development`, `staging`, `production`…). Mỗi Environment có đúng một root Config cùng tên; hai thứ được tạo cùng lúc và archive cùng lúc.
- **Config** là tập key/giá trị của một Project tại một Environment; là đơn vị được cấp quyền, được mã hóa và được nhân bản.
- **Branch config** kế thừa từ một root Config cùng Environment, một tầng, ghi đè theo từng key (ví dụ `dev_alice` kế thừa `dev`). `unset` trong branch nghĩa là bỏ ghi đè, quay về kế thừa root; v1 không có cách ẩn key của root. Root `unset` một key mà branch đang ghi đè thì giá trị ghi đè vẫn giữ. Config cá nhân chỉ là Branch config được Grant cho các máy của một Member.

#### Tên

- Slug Project và Environment (cũng là tên root Config): `[a-z0-9][a-z0-9-]*`, không có `_`.
- Branch config: `<env>_[a-z0-9][a-z0-9_-]*`. Dấu `_` đầu tiên luôn tách tên root khỏi phần branch, nên nhìn tên là biết Environment.
- Không đổi tên Project, Environment hay Config ở v1. Muốn đổi thì tạo mới, chuyển key bằng `secrets download | secrets upload`, rồi archive cái cũ.
- Mọi chỗ trỏ tới Config đều phân giải theo tên: `kith.yaml`, tham chiếu, `-c`, `KITH_CONFIG` và Active config.
- Hai Admin đồng thời tạo cùng một tên (offline): cả hai Config được giữ. Tên thuộc về Config thắng theo HLC, rồi public key Machine. Config thua hiện dưới tên `<tên>#<short hash của Change tạo nó>`; TUI và `doctor` cảnh báo; Admin archive nó. Máy đang dùng tên đó chuyển sang Config thắng từ lần `run` sau, kèm cảnh báo trên stderr.

### 5.2 Key và giá trị

- Giá trị luôn là văn bản UTF-8, không có NUL. Dữ liệu nhị phân lưu dưới dạng chuỗi base64; không có kiểu giá trị riêng.
- Tối đa **64 KiB** mỗi giá trị, tính theo bytes đã lưu. Vượt thì `secrets set` từ chối. Không có giới hạn tổng theo Config. Giới hạn chỉ được nới, không được hạ.
- Tên key theo mẫu tên biến môi trường `[A-Za-z_][A-Za-z0-9_]*`, tối đa 255 byte.
- Tiền tố `KITH_` là dành riêng. Config có key `KITH_*` thì `run` báo lỗi.
- Giá trị không bí mật theo Environment (`FLAVOR`, `APP_ENV`) là key bình thường.

### 5.3 Tham chiếu

- Cú pháp như Doppler: `${KEY}` (cùng Config), `${config.KEY}` (Config khác cùng Project), `${project.config.KEY}` (Project khác). Phép đổi tên hay dùng chung key giữa các app đều là tham chiếu trong Config, không nằm trong Setup.
- Resolve lúc đọc, đệ quy. Đích nằm ở Config mà máy không có Grant thì `run` dừng và báo lỗi nêu tên Config đó. Grant một Config không tự kéo theo Grant tới các Config nó tham chiếu. Key không tồn tại, Config hay Project lạ, và vòng tham chiếu (báo cả đường đi, ví dụ `app.dev.A -> app.staging.B -> app.dev.A`) đều là lỗi.
- "Cùng Config" là Config đang được đọc. Giá trị của root có `${KEY}`, đọc qua Branch config, thấy giá trị ghi đè của branch. Theo một tham chiếu sang Config khác thì Config đó thành Config đang đọc, kể cả cho các `${KEY}` lồng trong nó.
- Chỉ chuỗi đúng ngữ pháp mới là tham chiếu: `${` ‖ (slug Project `.`)? (tên Config `.`)? ‖ tên key ‖ `}`. Chuỗi khác (`$HOME`, `${a b}`, `${a.b.c.D}`) giữ nguyên. Không có cú pháp escape.
- Lịch sử, rollback và TUI làm việc trên chuỗi thô; TUI hiện nguyên `${...}`. `download` resolve như `run` (nó xuất Config cho CI/deploy, nơi `${...}` vô dụng); `download --raw` giữ chuỗi thô để chuyển key sang Config khác bằng `upload` mà không mất tham chiếu.

### 5.4 Active config

- Config mà một Machine dùng cho một Project khi lệnh không chỉ định. Lưu trong trạng thái cục bộ của máy, **theo Project** (không theo đường dẫn), nên áp dụng cho mọi worktree.
- Thứ tự ưu tiên: `-c <config>` > biến `KITH_CONFIG` > `kith use <config>` > `config` trong Setup > Config duy nhất của Project (nếu Project chỉ có một). Không ra được thì báo lỗi kèm danh sách Config.
- `config` trong Setup chỉ áp dụng khi Setup gọi đúng Project đang chọn: `kith run -p khác` trong thư mục app không mượn `config` của app.
- Lưu ở `active-configs.json` trong thư mục trạng thái (mục 11.6), khóa theo id Project. Active config trỏ tới tên không còn trong Project thì bị bỏ qua kèm cảnh báo trên stderr, và thứ tự ưu tiên đi tiếp.
- `kith use --all <config>` quét `**/kith.yaml` từ gốc git và đặt Active config cho mọi Project có Config trùng tên; Project thiếu Config đó thì được báo, lệnh không dừng.

Nguồn: [Khảo sát mô hình Doppler](https://github.com/nd2204/kith/issues/3), [Mô hình ghi và gộp](https://github.com/nd2204/kith/issues/5), [Định dạng file Setup](https://github.com/nd2204/kith/issues/7), [Secret dạng file](https://github.com/nd2204/kith/issues/26), [Khởi tạo Machine và tạo Project, Environment, Config](https://github.com/nd2204/kith/issues/31), [ADR 0004](./adr/0004-moi-app-mot-project-setup-khong-bien-doi-key.md), [ADR 0010](./adr/0010-goi-config-theo-ten-khong-doi-ten.md).

## 6. File Setup `kith.yaml`

### 6.1 Vị trí và phân giải

- Tên file `kith.yaml`, không ẩn, commit vào repo. Mỗi thư mục app một file.
- kith dùng file gần nhất khi đi ngược lên từ thư mục hiện tại, dừng ở gốc git (thư mục chứa `.git`, là thư mục hoặc file của worktree). Ngoài git work tree thì đi tới gốc filesystem. Không thấy file nào thì báo lỗi kèm gợi ý `kith setup`.
- Setup cũng chọn Project cho mọi lệnh khác (mục 19.1). File chỉ được đọc khi cần, nên `-p` và `KITH_PROJECT` không vấp file hỏng.
- Setup lồng nhau không kế thừa nhau: file gần nhất thắng, chỉ cần đọc một file là biết lệnh nào sẽ chạy.
- TUI và `use --all` liệt kê app bằng cách quét `**/kith.yaml` từ gốc git (ngoài git work tree thì từ thư mục hiện tại), bỏ qua thư mục ẩn và `node_modules`. Không có file workspace.
- `kith run` đọc thẳng file đã commit; không có bước `setup` bắt buộc, không ghi ánh xạ thư mục vào trạng thái máy.

### 6.2 Schema

```yaml
version: 1                      # bắt buộc; version lạ → từ chối, trường lạ → cảnh báo
project: vet45-erp              # slug Project
config: dev                     # Config mặc định
requires: [SUPABASE_URL, SUPABASE_ANON_KEY]   # chỉ tên key
commands:
  debug:
    run: flutter run --flavor "$FLAVOR" --dart-define-from-file="$KITH_MOUNT"
    description: Flutter run with the active flavor
    dir: .                      # tương đối với kith.yaml
    mount: json                 # json | env
  release-android:
    run: flutter build appbundle --flavor prod
    environments: [production]
    files:
      android/app/google-services.json: GOOGLE_SERVICES_JSON
      android/app/upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }
  test: flutter test            # dạng rút gọn
```

Setup **không** lọc, không đổi tên và không đặt giá trị mặc định cho key. Giá trị mặc định là giá trị trong root Config.

### 6.3 Named command

| Trường | Ý nghĩa |
|---|---|
| `run` | Một dòng shell. `sh -c` trên macOS/Linux, PowerShell trên Windows. Không có biến thể theo hệ điều hành, không có template. |
| `description` | Hiển thị trong TUI và bộ chọn inline. |
| `dir` | Thư mục chạy, tương đối với `kith.yaml`; được dùng `..` nhưng không ra ngoài gốc git. Mặc định là thư mục chứa `kith.yaml`. |
| `environments` | Danh sách Environment được phép; so theo Environment nên Branch config cũng thỏa. Vi phạm thì báo lỗi, không có cờ vượt rào. |
| `mount` | `json` hoặc `env`: bật Mount cho lệnh (mục 7.3). |
| `files` | Đường dẫn → key, hoặc `{ key, decode: base64\|none }`: bật Secret file (mục 7.4). Key được trỏ tới coi như nằm trong `requires`. Hai đường dẫn trỏ cùng một file là lỗi. |

- Tên lệnh theo mẫu `[a-z0-9][a-z0-9:_-]*` (ví dụ `deploy-ios:erp`).
- Dạng rút gọn `name: <dòng shell>`.

### 6.4 `kith setup`

Tạo hoặc sửa `kith.yaml` một cách tương tác: hỏi Project và Config, gợi ý `requires` (mặc định là `requires` đang có, không thì mọi key của Config nếu máy đọc được). Sửa thì sửa file gần nhất, chỉ đụng `project`, `config`, `requires`; Named command và comment giữ nguyên. Không có file thì tạo trong thư mục hiện tại. Không bắt buộc trước `run`. Chỉ cho chọn trong các Project máy đã biết; không có Project nào thì gợi ý `kith projects create` hoặc `kith join <invite>` rồi dừng. `setup` không bao giờ ghi vào log Project.

Nguồn: [Định dạng file Setup và Named command](https://github.com/nd2204/kith/issues/7), [ADR 0004](./adr/0004-moi-app-mot-project-setup-khong-bien-doi-key.md), [ADR 0008](./adr/0008-tuong-thich-phien-ban-bang-khung-header-co-dinh-va-format-floor.md) (trường `version`).

## 7. `kith run` và inject secret

### 7.1 Các dạng gọi

- `kith run <name> [-- args]`: chạy Named command. Tham số sau `--` được shell-escape rồi nối vào cuối dòng `run`.
- `kith run -- <cmd> [args]`: chạy lệnh tùy ý với secret của Config.
- `kith run` không kèm tên: mở bộ chọn **inline** ngay dưới prompt (không dùng alt screen, cao tối đa 25 dòng), vẽ ra stderr. Bộ chọn là list của Bubbles theo bố cục ví dụ `list-default` của Bubble Tea, nhưng bằng bảng màu của TUI (chỉ 16 màu ANSI, theo theme của terminal: tiêu đề và vạch `▌` của dòng đang chọn màu accent, phím trong help màu cyan, phần còn lại mờ; `tui.ListStyle`): tiêu đề `Run with <Config>` (Config như `-c` và mục 5.4 chọn), thanh trạng thái `N commands`, mỗi lệnh hai dòng (tên, mô tả), phân trang bằng chấm khi không vừa, dòng help. `/` lọc theo tên hoặc mô tả, không phân biệt hoa thường, theo chuỗi con (như bảng lệnh trong TUI, không fuzzy). Lệnh `run` sẽ từ chối (vi phạm `environments`, thiếu key trừ khi `--allow-missing`) hiện mờ, mô tả thay bằng `⊘ <lý do>`, `enter` trên nó chỉ báo lý do. Chọn xong thì bộ chọn biến mất và lệnh chạy như `kith run <name>`. `esc` hoặc `q` thì không chạy gì, mã thoát 130. stdin không phải terminal thì báo lỗi kèm danh sách lệnh. Config không dùng được (không có Grant, archive) thì báo lỗi trước khi mở bộ chọn.
- `kith run -- <cmd>` chạy thẳng lệnh, không qua shell, trong thư mục hiện tại; không cần `kith.yaml` nếu chọn được Project. Không tìm thấy lệnh thì mã thoát 127.
- Cờ chung: `-c <config>`, `--mount <json|env>` (ghi đè trường `mount`; dùng được cả với `-- <cmd>`), `--allow-missing`, `--sync`.

### 7.2 Trình tự

1. Tìm `kith.yaml` gần nhất; chọn Config theo thứ tự ưu tiên ở mục 5.4.
2. Máy chưa có Grant tới Config thì dừng và chỉ sang luồng xin quyền (mục 10.2).
3. Config đã archive thì dừng, exit khác 0, chỉ cách `kith configs unarchive`.
4. Kiểm `environments`; vi phạm thì dừng.
5. Resolve Config (kế thừa root, tham chiếu). Tham chiếu tới Config không có Grant thì dừng.
6. Kiểm `requires` và các key mà `files` trỏ tới: thiếu thì dừng và liệt kê; `--allow-missing` bỏ qua (Secret file thiếu key thì không ghi file đó).
7. Key trùng tiền tố `KITH_` thì dừng.
8. Có Conflict: dùng giá trị thắng tạm, in cảnh báo ra stderr. Config đang đóng băng do lệch phiên bản: in một dòng cảnh báo ra stderr. Không chặn.
9. Ghi Mount và Secret file (nếu có), xong hết rồi mới chạy tiến trình con.
10. Chạy tiến trình con với env = môi trường hiện tại + Config đã resolve + `KITH_PROJECT`, `KITH_CONFIG`, `KITH_ENVIRONMENT` (+ `KITH_MOUNT` nếu có Mount).
11. Nhận SIGINT/SIGTERM thì chuyển cho tiến trình con và chờ nó thoát. Ngoại lệ: SIGINT khi kith đang ở foreground process group của terminal thì không chuyển, vì Ctrl-C đã tới tiến trình con trực tiếp; chuyển thêm thành hai lần, nhiều công cụ hiểu là buộc thoát. Trên Windows Ctrl-C tới mọi tiến trình của console; kith chỉ chờ.
12. Tiến trình con thoát (bất kể mã thoát) thì xóa Mount và Secret file. Mã thoát và tín hiệu được truyền nguyên vẹn ra ngoài: tiến trình con chết vì tín hiệu thì kith tự gửi lại đúng tín hiệu đó cho mình.

**Bất biến**:

- stdout chỉ dành cho tiến trình con. Mọi output của kith, kể cả cảnh báo, đi ra stderr (vì `flutter run --machine` trao đổi JSON qua stdout).
- `run` không bao giờ chờ mạng, trừ khi có `--sync` (mục 11.2). Không cần Agent đang chạy.
- Mount và Secret file là ảnh chụp lúc khởi động; giá trị mới chỉ có hiệu lực khi chạy lại lệnh. Không có `--watch`.

### 7.3 Mount

File tạm chứa toàn bộ Config đã resolve cộng các biến `KITH_*`, đúng tập mà env nhận. Dành cho công cụ đọc secret từ file, điển hình là Flutter `--dart-define-from-file`. Secret **vẫn được inject vào env**; Mount là phần cộng thêm (khác `doppler run --mount`).

- **Định dạng**, phải ghi rõ, không có mặc định:
  - `json`: object phẳng, giá trị luôn là chuỗi. Tài liệu khuyên Flutter dùng `json`.
  - `env`: mỗi dòng `KEY="value"`, dùng chung bộ ghi với `secrets download`.
  - Đuôi file khớp định dạng.
- **File thường, không phải FIFO**: Flutter kiểm bằng `isFileSync` và đọc file nhiều lần lúc khởi động.
- **Vị trí**, không bao giờ trong repo; thư mục 0700, file 0600, tên `kith-<pid>-<16 hex ngẫu nhiên>.<json|env>` với pid của `kith run`:
  - Linux: `$XDG_RUNTIME_DIR/kith/` (tmpfs); không có thì `os.TempDir()/kith-<uid>/`.
  - macOS: `$TMPDIR/kith/` (thư mục riêng của user); không có `$TMPDIR` thì `/tmp/kith-<uid>/`.
  - Windows: `%LOCALAPPDATA%\Temp\kith\`, ACL chỉ cấp cho user (DACL được bảo vệ, một entry duy nhất là SID của user, thư mục truyền xuống file).
  - Trên Unix, thư mục đã có sẵn phải là thư mục thật thuộc user (không phải symlink); sai thì dừng, vì `/tmp` dùng chung. Trên Windows, ACL được đặt lại mỗi lần.
- **Dọn**: xóa khi tiến trình con thoát; không xóa sớm. Tiến trình con chết vì tín hiệu thì Mount được xóa trước khi kith tự gửi lại tín hiệu đó. Mount sót do `kill -9` được lần `run --mount` sau (lúc tạo Mount mới) hoặc Agent lúc khởi động dọn, dựa vào pid trong tên đã chết. Code dọn là `mount.Sweep(dir)`.

### 7.4 Secret file

Ghi giá trị của một key ra một đường dẫn cố định mà công cụ cần (keystore Android, `google-services.json`, `.p8` của App Store Connect), chỉ trong lúc lệnh chạy.

- **Đường dẫn**: tương đối với thư mục làm việc của lệnh (`dir`); cho phép `~/…` và đường dẫn tuyệt đối. Ngoài `~` không mở rộng biến nào. Dấu `/` dùng được trên mọi hệ điều hành.
- **`decode`**: `none` (mặc định, ghi nguyên văn bản) hoặc `base64` (chuẩn, có padding; khoảng trắng và xuống dòng do công cụ base64 ngắt dòng được bỏ qua). Không ghép nhiều key vào một file. Base64 không hợp lệ thì dừng trước khi ghi bất kỳ file nào, kể cả Mount.
- **Từ chối ghi** (dừng trước khi ghi, báo đường dẫn):
  - Đã có file ở đó mà không phải đồ sót của một lần `run` đã chết (theo sổ). Đồ sót thì dọn rồi chạy tiếp. Không ghi đè, không sao lưu rồi khôi phục; quy tắc này cũng chặn hai `run` song song ghi cùng chỗ (báo pid của `run` đang giữ file; so theo file chứ không theo chuỗi đường dẫn, vì hai `run` có thể đi tới cùng file qua symlink khác nhau).
  - Đường dẫn nằm trong git work tree mà chưa được gitignore (`git check-ignore`, chạy từ thư mục cha gần nhất đã có, nên kiểm được cả khi thư mục cha chưa tồn tại): in dòng cần thêm vào `.gitignore`, dạng `/<đường dẫn từ gốc git>`. Không có cờ bỏ qua. Ngoài repo, hoặc máy không có git, thì không kiểm.
- **Quyền**: file 0600 (Windows: ACL chỉ user); thư mục cha chưa có thì tạo với 0700. Ghi hỏng giữa chừng thì gỡ những file đã ghi và dừng.
- **Sổ**: trước khi ghi, kith ghi vào thư mục trạng thái, mỗi lần `run` một file `secret-files/<pid>-<16 hex>.json` (ghi file tạm rồi rename): pid, đường dẫn, SHA-256 nội dung, các thư mục sẽ tạo. Lệnh xong thì file sổ bị xóa cùng Secret file.
- **Dọn**: vòng đời như Mount. Chỉ xóa file khi hash còn khớp; file đã bị sửa thì giữ lại và cảnh báo. Chỉ xóa thư mục do kith tạo, khi đã trống. Đồ sót do `kill -9` (sổ có pid đã chết) được lần `run` ghi Secret file kế tiếp hoặc Agent lúc khởi động dọn; code dọn là `secretfile.Sweep(dir)`. Ghi hỏng giữa chừng chỉ gỡ những gì chính lần ghi đó tạo ra.
- Key mà `files` trỏ tới vẫn có trong env và Mount (Setup không biến đổi key).
- Không có cờ `run --file` ở v1. Với `run -- <cmd>` tùy ý, tài liệu có công thức `base64 -d` trong dòng shell.

### 7.5 Lưu ý bảo mật cho Flutter, và quy tắc tách Project deploy

flutter_tools mã hóa dart-define bằng base64 (đảo ngược được), ghi vào `ios/Flutter/Generated.xcconfig`, `flutter_export_environment.sh`, dòng lệnh Gradle, và nhúng vào bản build. Vì vậy:

- Config của app Flutter chỉ chứa key phía client.
- Secret dùng để ký và upload (keystore, `.p8`, key App Store Connect) nằm ở một Project deploy riêng; Named command của Project đó trỏ `dir:` về app.
- Named command có Secret file mà Mount là `json` (từ trường `mount` hay cờ `--mount json`) thì `run` cảnh báo.

### 7.6 Windows

- Dòng `run` chạy trong PowerShell (`pwsh` nếu có, không thì `powershell.exe`, với `-NoProfile`), nên phải viết `$env:KITH_MOUNT`. Tham số sau `--` được quote theo kiểu PowerShell. Setup viết cho Unix không chạy trên Windows; kith không tự thay `$KITH_*`. Tài liệu ghi rõ giới hạn này (Windows là tier 2).
- Giá trị dài hơn 32.767 ký tự: `run` cảnh báo và bỏ key đó khỏi env; Secret file vẫn được ghi.

### 7.7 IDE

Không thêm tính năng. Tài liệu có công thức cho VS Code (Dart-Code): Named command `debug` như trên; wrapper `exec kith run debug -- "$@"`; trong `launch.json`, `customTool` trỏ tới wrapper và `customToolReplacesArgs: 1`. Không làm được thì dùng `download`.

### 7.8 Session nhúng trong TUI

Chạy Named command trong TUI dùng đúng các quy tắc trên (Mount, Secret file, tín hiệu, dọn), trong một PTY: bước 1–10 của mục 7.2 y như `kith run <name>` không cờ, chỉ khác tiến trình con nhận PTY làm stdin/stdout/stderr thay cho terminal của kith. Code: `runner.prepare` (dùng chung với `run`), `internal/session` (PTY qua `charmbracelet/x/xpty`, màn hình qua trình giả lập `charmbracelet/x/vt`).

- **Config**: như `kith run` chạy từ thư mục mở TUI (mục 5.4), thường là Active config; `kith.yaml` là file gần nhất dưới gốc git có `project` là Project đang xem, không nhất thiết là file gần thư mục hiện tại nhất.
- **Tín hiệu**: tiến trình con là session leader với PTY là terminal điều khiển, nên Ctrl-C gõ vào session tới đúng nhóm tiến trình của lệnh, không tới kith. Dừng session (`x`) gửi SIGTERM cho nhóm tiến trình của lệnh, sau 5 giây chưa thoát thì SIGKILL. Thoát TUI (`q`, Ctrl-C ngoài session, SIGTERM tới kith) dừng mọi session đang chạy theo cách đó và chờ dọn xong rồi mới thoát. Không có bước gửi lại tín hiệu của mục 7.2: TUI không kết thúc theo lệnh.
- **Dọn**: Mount và Secret file bị xóa khi tiến trình con thoát, dù tự thoát hay bị dừng; session tự thoát vẫn nằm trong danh sách với cách nó kết thúc (`exit N`, `killed: <tín hiệu>`) cho tới khi đóng bằng `x`. Mount mang pid của tiến trình TUI, nên đồ sót khi TUI bị `kill -9` được `mount.Sweep` dọn như với `run`.
- **Windows**: dùng ConPTY qua cùng seam; dừng session là kết thúc tiến trình (Windows không có SIGTERM).

Nguồn: [Inject secret cho công cụ cần file](https://github.com/nd2204/kith/issues/6), [Secret dạng file ghi ra đường dẫn cố định](https://github.com/nd2204/kith/issues/26), [Định dạng file Setup](https://github.com/nd2204/kith/issues/7), [Bố cục TUI](https://github.com/nd2204/kith/issues/9).

## 8. Thao tác secret

| Lệnh | Hành vi |
|---|---|
| `kith secrets` | Liệt kê key: KEY, VALUE (che, `--reveal` để hiện chuỗi thô, chưa resolve), SOURCE, FLAGS (`conflict`, `rotate`). SOURCE là `ref` nếu giá trị có tham chiếu; nếu không thì `override` (đặt trong Branch config), `↳ dev` (kế thừa từ root `dev`), hoặc `-` (đặt trong root Config; `""` ở `--json`). Không có Grant thì báo `no Grant`, vì tên key cũng được mã hóa. |
| `kith secrets get <KEY>` | In giá trị (đã resolve) đúng từng byte; chỉ thêm xuống dòng khi stdout là terminal. Chạy cả với Config đã archive. Có Conflict thì cảnh báo stderr. |
| `kith secrets set <KEY> [value]` | Ghi một Change cục bộ, luôn thành công kể cả offline. Xong thì nudge Agent; Agent không chạy thì báo "not synced". Không có `value` thì đọc từ stdin: một dòng ẩn nếu là terminal, nếu không thì nguyên nội dung tới hết input. |
| `kith secrets set <KEY> --from-file <path\|-> [--base64]` | Lưu nguyên nội dung file. Không phải UTF-8 hoặc có NUL thì từ chối và gợi ý `--base64`. `--base64` mã hóa trước khi lưu; 64 KiB tính sau khi mã hóa. Không tự đoán định dạng. |
| `kith secrets unset <KEY>` | Change xóa key (trong branch: bỏ ghi đè). |
| `kith secrets download [--format env\|json] [--out <path>] [--raw]` | Ảnh chụp một lần, mặc định ra stdout, đã resolve tham chiếu (đúng tập `run` inject, chưa có biến `KITH_*`); tham chiếu không resolve được thì lỗi, không in gì. `--raw` giữ chuỗi thô. Branch config xuất cả key kế thừa. Không có `--format` thì `json` nếu `--out` có đuôi `.json`, còn lại `env`. `--out` (tương đối với thư mục làm việc) thay file trọn vẹn, file 0600; nằm trong git work tree mà chưa gitignore (`git check-ignore`) thì cảnh báo trên stderr. Không có chế độ giữ file luôn mới, không có cờ lọc key. |
| `kith secrets upload <file\|->` `[--format env\|json]` | Nạp mọi key trong file (hoặc stdin với `-`) vào Config trong **một** Change; key không có trong file được giữ nguyên. Không có `--format` thì `json` nếu file có đuôi `.json`, còn lại `env`. File có chỗ không đọc chắc được (sai cú pháp, key trùng, key hay giá trị không hợp lệ) thì từ chối, báo dòng, không ghi gì. File không có key thì không ghi Change. Dùng chung cho mọi repo chuyển từ `.env`. |
| `kith conflicts` | Liệt kê các Conflict trong mọi Config máy này đọc được (chưa archive), hoặc chỉ Config `-c`. Mỗi giá trị đang tranh một dòng: CONFIG, KEY, VALUE (che, `--reveal` để hiện; `(unset)` với `unset`), MACHINE, TIME (HLC), IN USE (`*` ở giá trị thắng tạm); giá trị thắng tạm đứng đầu. Không có thì in `No conflicts.`. |
| `kith secrets resolve <KEY> [value]` | Có `value` thì ghi giá trị mới; `--pick <n>` giữ giá trị thứ n theo thứ tự `kith conflicts` (1 là giá trị đang dùng). Không có cả hai thì liệt kê các giá trị lên stderr và hỏi (không có mặc định; không có terminal thì lỗi nhắc `--pick`). Ghi một Change thường (`set`/`unset`) có cha là mọi head. Key không có Conflict thì lỗi; Conflict nằm ở root mà branch kế thừa thì lỗi chỉ sang `-c <root>`. |
| `kith secrets flag <KEY>` / `--all` | Gắn cờ "cần xoay secret" bằng tay. |
| `kith secrets unflag <KEY>` | Gỡ cờ mà không đổi giá trị. |
| `kith secrets history <KEY>` | Mục 13.2. |
| `kith secrets rollback <KEY> [--to <change> \| --at <time>]` | Mục 13.3. |
| `kith secrets reapply <change>` | Áp dụng lại một Change bị loại (mục 13.3). |
| `kith configs rollback [config] (--to <change> \| --at <time>)` | Rollback cả Config trong một Change (mục 13.3). |

**Định dạng file** (`download`, `upload`, Mount):

- `env`: mỗi key một dòng `KEY="value"`, sắp theo key. Trong dấu nháy kép, `\` và `"` có `\` đứng trước; xuống dòng và CR viết là `\n`, `\r`. `$` giữ nguyên, nên công cụ tự mở rộng `${VAR}` trong file dotenv thì nên đọc `json`. Khi đọc (`upload`), kith nhận thêm các dạng dotenv viết tay: dòng trống, dòng `#`, tiền tố `export`, giá trị không nháy (bỏ khoảng trắng hai đầu và comment ` #…` cuối dòng), giá trị nháy đơn (nguyên văn), và giá trị nháy kép trải nhiều dòng; trong nháy kép còn nhận `\t`, các escape khác giữ nguyên. Key xuất hiện hai lần là lỗi.
- `json`: object phẳng, giá trị luôn là chuỗi, sắp theo key, không escape `<>&`. Khi đọc, giá trị không phải chuỗi, object lồng, key trùng hay dữ liệu thừa sau object đều là lỗi.

Mọi thao tác ghi bị từ chối với Config đã archive. Mọi lệnh hiển thị giá trị che giá trị mặc định trừ khi có `--reveal` (lịch sử) hoặc đang `get` đúng key.

Nguồn: [Mô hình ghi và gộp](https://github.com/nd2204/kith/issues/5), [Inject secret cho công cụ cần file](https://github.com/nd2204/kith/issues/6), [Kế hoạch chuyển](https://github.com/nd2204/kith/issues/10), [Compaction và giữ lịch sử](https://github.com/nd2204/kith/issues/24), [Xem lịch sử và rollback](https://github.com/nd2204/kith/issues/25), [Secret dạng file](https://github.com/nd2204/kith/issues/26).

## 9. Danh tính, quyền và mã hóa

### 9.1 Machine và khóa

- Chủ thể được cấp quyền là **Machine**. Mỗi máy có một cặp khóa của kith, dùng chung cho mọi Project:
  - **age X25519** (`filippo.io/age`) để nhận data key của Config.
  - **Ed25519** để ký mọi Change và làm chứng chỉ mTLS.
- Private key nằm trong kho khóa của hệ điều hành, qua thư viện thuần Go (không CGO): `security` trên macOS, Secret Service qua D-Bus trên Linux, wincred trên Windows. Máy không có kho khóa thì lưu ở file 0600 và cảnh báo.
- **Member** là nhãn gom các Machine của một người (hoặc một vai trò như `ci`); không có khóa.

### 9.2 Project là phạm vi tin cậy

- Mỗi Project là một phạm vi tin cậy riêng; v1 không có Workspace chung.
- Danh sách Member, Machine (kèm public key) và bảng Grant là **dữ liệu của kith**, nằm trong log Project, được nhân bản tới mọi Machine của Project và chỉ hợp lệ khi có chữ ký hợp lệ. Mọi Machine trong Project đều thấy chúng.
- Không dựa vào policy tailnet (ACL, grants, CapMap): tag xóa danh tính user, Headscale không có Tailnet Lock, và ai sửa được policy tailnet thì cấp được quyền. `WhoIs` chỉ là kiểm tra phụ.

### 9.3 Admin

- Vai trò của một Member trong một Project. Mọi thay đổi về thành viên, Grant, tạo Environment và Config, archive và Format floor phải do một Machine của Member Admin ký. Ngoại lệ duy nhất: một Machine được tự gỡ chính nó.
- Project luôn có ít nhất một Admin; kith từ chối gỡ Machine cuối cùng có quyền Admin.
- Duyệt một máy vào Member là Admin cũng là trao quyền ký Admin cho máy đó; TUI và CLI nói rõ điều này lúc duyệt.
- `kith members promote <member>` và `kith members demote <member>`: Change do Admin ký. `promote` cảnh báo rằng mọi Machine của Member đó, kể cả máy thêm sau này, ký được Change Admin, rồi hỏi xác nhận (`--yes` để bỏ qua). `demote` áp dụng được cho chính mình nếu còn Admin khác; từ chối demote Admin cuối cùng (Recovery machine được tính, như `machines remove`). Hai Admin demote nhau đồng thời thì theo quy tắc nhân quả có sẵn (mục 12.4).

### 9.4 Grant

- Grant là quyền **đọc và ghi** của một Machine với một Config. Không có Grant chỉ đọc ở v1.
- Grant một Branch config bao gồm quyền đọc root của nó.
- Cấp quyền và bọc khóa là hai bước tách rời: Admin ký lệnh Grant trong log Project; tiến trình kith đầu tiên trên một Machine đang giữ Config thấy lệnh đó sẽ bọc data key cho máy mới. Nhờ vậy Admin không cần giữ secret. "Thấy" nghĩa là: Agent và `kith sync` mỗi khi log Project có thể vừa đổi (mục 11.4), và chính các lệnh ghi Grant (`grants add`, `machines approve --same-grants-as`) khi máy chạy lệnh đang giữ Config. Bọc là một Change khóa (mục 12.2) chứa mọi data key, mọi epoch mà máy bọc đang có, gửi tới mọi máy đọc được Config mà chưa có trong extension Recipients của Change khóa hợp lệ nào. Hai máy bọc cùng lúc thì ra hai Change khóa, cả hai hợp lệ, cái sau chỉ thừa.
- Máy mới vào Project không có Grant nào.
- **CLI** (tương đương `space` trong tab Machines của TUI):
  - `kith grants add <machine> <config>…` và `kith grants revoke <machine> <config>…`. Mỗi lần gọi là **một** Change: cấp nhiều Config thì áp dụng trọn vẹn hoặc không gì cả.
  - `--all` thay cho danh sách Config: mọi Config chưa archive của Project **lúc chạy lệnh**; Config tạo sau không tự được cấp. Không có `--environment`, vì cấp cả Environment sẽ kéo theo Branch config cá nhân của người khác.
  - `--same-as <machine>`: cấp thêm mọi Grant hiện có của máy kia (chỉ cộng, không thu hồi Grant thừa).
  - `--member <member>` thay cho `<machine>`: cấp cho mọi Machine **hiện có** của Member; máy thêm sau không tự nhận Grant.
  - `revoke` in hệ quả trước (xoay data key, số key bị gắn cờ cần xoay), rồi hỏi xác nhận, `--yes` để bỏ qua. `revoke <machine> --all` thu hồi mọi Grant nhưng giữ máy trong Project, khác `machines remove`.
  - Chưa Machine nào đang giữ Config online thì CLI báo "grant recorded; key will be wrapped when a machine holding `<config>` syncs".
  - Cấp cho Config đã archive vẫn được (mục 13.4).
  - `kith grants list [--machine <m>] [--member <m>] [-c <config>]`.

### 9.5 Mã hóa end-to-end theo Config

- Mỗi Config có một data key. Data key được bọc (stanza age) tới public key X25519 của từng Machine có Grant.
- Payload của từng Change (tên key, giá trị, HLC) mã hóa bằng data key với **XChaCha20-Poly1305**, nonce ngẫu nhiên 24 byte. Tên key cũng được mã hóa; metadata gộp không làm lộ tên key.
- Ciphertext của Config chỉ được nhân bản giữa các Machine có Grant; máy khác không giữ hộ, không chuyển tiếp. Ngoại lệ duy nhất: máy tạo Config mà không có Grant vẫn giữ Change đầu của log (mục 10.1) và **gửi** log đó cho máy có Grant, nhưng không bao giờ nhận.

### 9.6 Thu hồi

- Thu hồi Grant là một Change trong log Project, có hiệu lực ngay về mặt nhân bản: các Machine ngừng gửi Config cho máy đó.
- Data key được xoay (epoch mới) bởi tiến trình kith đầu tiên trên một Machine giữ Config thấy lệnh thu hồi. Trong lúc chờ, TUI hiện "revocation pending key rotation" và `configs list` hiện `⟳ rotation pending`. "Đang chờ" nghĩa là: một Machine không còn đọc được Config nằm trong Recipients của một Change khóa hợp lệ mà chưa Change xoay nào có nó trong quá khứ nhân quả. Thu hồi Grant trên Branch config làm máy mất quyền đọc root thì root cũng phải xoay.
- Giá trị cũ coi như đã lộ: kith gắn cờ "cần xoay secret" cho các key của Config đó và liệt kê chúng, nhưng không ép và không chặn `run`.

### 9.7 Mô hình kẻ tấn công

- Machine có Grant được tin về giá trị (data key đối xứng cho phép nó ghi bất kỳ giá trị nào), nhưng không đóng giả được máy khác, và không ký lại được Change của máy khác (kể cả máy đã thu hồi) mà không bị phát hiện.
- Machine trong Project không có Grant, hoặc máy đã bị thu hồi (vẫn giữ key các epoch cũ), không tạo được Change hợp lệ ngoài quy tắc quá khứ nhân quả.
- Bên ngoài Project, kể cả người có ciphertext từ đĩa, từ file backup hay trên đường truyền, không đọc được, không tạo được Change, và không ghép được Change vào chỗ cha, Config hay epoch khác.
- Đọc không để lại dấu vết: lịch sử chỉ chứa thao tác ghi. Đây là hệ quả của local-first, tài liệu ghi rõ.

Nguồn: [Chọn lớp mạng riêng](https://github.com/nd2204/kith/issues/2), [Mô hình cấp, thu hồi quyền](https://github.com/nd2204/kith/issues/4), [Ràng buộc tác giả vào Change](https://github.com/nd2204/kith/issues/14), [ADR 0001](./adr/0001-machine-la-recipient-quyen-trong-du-lieu-kith.md), [ADR 0002](./adr/0002-age-x25519-va-ed25519.md).

## 10. Vòng đời Machine

### 10.1 Khởi tạo

- **`kith init`** chỉ khởi tạo Machine: sinh cặp khóa, đặt tên hiển thị của Machine (mặc định là hostname chuẩn hóa thành slug, mục 10.8), hỏi có cài Agent không (mặc định có). Chạy lại thì chỉ in fingerprint. `projects create` và `join` tự gọi `init` khi máy chưa có khóa. `init` không tạo Project và không đặt Member (Member được gán theo từng Project).
- **`kith projects create <slug> [--member <m>] [--environments a,b,c]`** ghi Change đầu tiên của log Project: id Project, slug, Format floor ban đầu (format cao nhất mà binary tạo ghi được), một Member sáng lập có vai trò Admin và Machine hiện tại thuộc Member đó. Tên Member sáng lập lấy từ `--member`; không có cờ thì hỏi, mặc định `$USER` (`%USERNAME%` trên Windows). Không có terminal để hỏi và không có `$USER` (CI, container) thì lệnh dừng trước khi ghi gì, báo truyền `--member` hoặc đặt `$USER`. Mặc định không có Environment nào; `--environments` tạo luôn chúng trong cùng Change.
- **`kith environments create <slug> [--grant <machine>…]`** (Admin) tạo Environment cùng root Config.
- **`kith configs create <env>_<hậu tố> [--grant <machine>…]`** (Admin) tạo Branch config; root suy ra từ tên.
- **Grant ban đầu** nằm trong cùng Change tạo Config, mặc định cấp cho máy tạo. `--grant` (lặp được, nhận Machine theo tên hoặc tiền tố fingerprint, mục 10.8) thay danh sách đó, nên có thể bỏ máy tạo ra. Máy tạo sinh data key epoch đầu, bọc tới các máy được Grant, rồi bỏ data key nếu bản thân không có trong danh sách: Admin vẫn không phải giữ secret. Với Branch config, quyền đọc root của máy được Grant do máy đang giữ root bọc, như mọi Grant khác.
- Tạo Environment trong Project đã archive, hoặc Branch config từ root đã archive, thì bị từ chối kèm lời chỉ cách unarchive.

### 10.2 Invite và join

- `kith invite [-p <project>] [--ttl <dur>]` (Admin) in một **Invite**: mã gồm id Project, tên MagicDNS và fingerprint khóa của Machine Admin, có trường version. TTL mặc định 24 giờ. Dùng được nhiều lần trong thời hạn. `kith invite --revoke` hủy **mọi** Invite còn hạn mà máy này đã tạo cho Project; không có `invite list`, không hủy riêng từng mã. Invite tự nó không cấp quyền gì. Admin cũng tạo và thu hồi Invite trong TUI, và máy mới join được từ TUI (mục 15.6).
- `kith join <mã>`: sinh khóa nếu chưa có, in fingerprint, nối tới Agent của Admin và kiểm chứng chỉ server với fingerprint trong mã, rồi gửi yêu cầu kèm tên Machine. Hỏi có cài Agent không.
- **Mã Invite**: `kith_` rồi base32 thường không padding của: version u8 (hiện là 1) ‖ id Project [16] ‖ fingerprint Machine Admin [32] ‖ secret ngẫu nhiên [16] ‖ cổng Agent u16 ‖ độ dài tên u8 ‖ tên MagicDNS ‖ 4 byte đầu SHA-256 của phần trước (bắt mã chép thiếu hay gõ sai). Cổng lấy từ Agent đang chạy qua IPC; Agent không chạy thì lấy cổng mặc định và cảnh báo. Máy tạo Invite chỉ giữ SHA-256 của secret, trong `invites.json` ở thư mục trạng thái, kèm id Project và lúc hết hạn; Agent đọc file này ở mỗi yêu cầu nên `--revoke` có hiệu lực ngay.
- Agent của Admin nhận client lạ ở đúng một endpoint `join`, chỉ cho máy mang Invite hợp lệ, và giới hạn **5** yêu cầu đang chờ cho mỗi mã. Muốn duyệt thì Agent của Admin phải đang chạy.
- `join` kiểm chứng chỉ của Agent với fingerprint trong mã, gửi yêu cầu rồi hỏi lại mỗi 2 giây cho tới khi được duyệt, bị từ chối, hoặc người dùng ngắt (yêu cầu vẫn chờ; chạy lại đúng lệnh đó để chờ tiếp). Được duyệt thì kéo log Project ngay trên kết nối đó và ghi địa chỉ Agent vào sổ địa chỉ. Máy đã là Machine của Project thì được báo đã duyệt, bất kể Invite còn hạn hay không.
- Yêu cầu đang chờ **chỉ nằm trên Machine đã tạo Invite**, không ghi vào log Project (log không chứa dữ liệu của máy chưa được tin). Duyệt từ xa thì SSH vào máy đó. Yêu cầu hết hạn cùng Invite.
- Admin duyệt trong TUI hoặc CLI: đối chiếu fingerprint và `WhoIs`, gán máy vào một Member (có sẵn hoặc mới), rồi ký một Change. Tùy chọn trong cùng Change: "grant the same as Machine X" và "also remove Machine X".
- **CLI duyệt join** (nói chuyện với Agent cục bộ qua IPC):
  - `kith machines pending`: FINGERPRINT, REQUESTED NAME, WHOIS (user và host trên tailnet), AGE.
  - `kith machines approve <fingerprint> --member <m> [--name <n>] [--same-grants-as <machine>] [--replace <machine>]`. Yêu cầu chỉ gọi được theo **tiền tố fingerprint** (tối thiểu 8 hex), không theo tên tự khai, để buộc Admin đối chiếu với fingerprint mà `join` in ra. Trước khi ký, CLI hiện đầy đủ fingerprint, WhoIs, tên rồi hỏi xác nhận; `--yes` để bỏ qua.
  - `--member` bắt buộc, không có mặc định; ở chế độ tương tác thì hỏi. Tên chưa có thì hỏi "create new Member?". Member là Admin thì cảnh báo đang trao quyền ký Admin.
  - `--name` ghi đè tên máy tự khai; bắt buộc khi tên trùng.
  - `--same-grants-as X` và `--replace X` độc lập, như hai tùy chọn của TUI. `--replace` gỡ X với lý do `lost` trong cùng Change. Đổi máy thường dùng cả hai.
  - `kith machines deny <fingerprint>`: bỏ yêu cầu, không ghi gì vào log. Máy đó không gửi lại được bằng cùng Invite (Agent nhớ trong bộ nhớ). Muốn chặn mọi yêu cầu mới thì `invite --revoke`.
- Máy cũ không tự duyệt được máy mới của cùng Member (chặn kẻ trộm máy cũ thêm máy của họ). Luật nằm trong log Project: Change có `AddMachine` vào Member của chính máy ký thì bị loại. CLI báo lỗi trước và gợi ý nhờ Admin khác hoặc `kith recover`.

### 10.3 Gỡ Machine

- `kith machines remove <machine>`: **một Change** trong log Project. Máy ra khỏi Project, mọi Grant mất theo, mỗi Config máy đó từng giữ được xoay data key như thu hồi.
- Admin gỡ được mọi Machine, luôn với lý do `lost`. Một Machine tự gỡ chính nó với lý do `lost` hoặc `retired`.
  - `lost`: xoay data key và gắn cờ "cần xoay secret" cho mọi key của các Config máy đó từng giữ.
  - `retired`: kith xóa khóa và bản sao cục bộ trên máy; vẫn xoay data key nhưng không gắn cờ.
- Chữ ký cũ theo quy tắc nhân quả của thu hồi (mục 12.4): Change nằm trong quá khứ nhân quả của lệnh gỡ vẫn hợp lệ; Change đồng thời hoặc đến sau bị loại nhưng vẫn hiển thị. Quy tắc này cũng chặn kẻ trộm ký Change mới trỏ tới cha cũ.
- Public key của máy đã gỡ bị cấm vĩnh viễn trong Project; muốn vào lại phải `join` với khóa mới.
- `kith members remove <member>`: một Change gỡ mọi Machine của Member với lý do `lost`, và bỏ vai trò Admin nếu có.

### 10.4 Recovery machine và khôi phục Admin

- `kith machines create --recovery`: tạo một Machine của một Member Admin, xuất khóa ra để cất offline. Máy này không chạy kith thường xuyên. Không có luật gộp mới: quyền ký Admin đến từ vai trò của Member.
- `kith recover`: nạp khóa Recovery machine vào bộ nhớ, ký một Change duyệt máy hiện tại vào Member Admin (hoặc phong Admin cho một Member), rồi bỏ khóa đi, không ghi xuống đĩa.
- Lộ khóa Recovery machine thì gỡ nó với lý do `lost` và tạo cái mới.
- Lối thoát cuối cùng khi không có Recovery machine: các máy còn Grant tạo Project mới rồi nạp lại dữ liệu; thành viên và Grant phải dựng lại.

### 10.5 Sao lưu

- Recovery machine có thể nhận Grant (bọc data key chỉ cần public key). Mỗi lần xoay, máy online tự bọc khóa mới cho nó.
- `kith backup export`: xuất các Change đã mã hóa của những Config được chọn cùng các data key đã bọc ra một file có trường version. Người dùng tự cất. Không có lịch sao lưu tự động.
- `kith backup import`: khôi phục trên một Machine có Grant, hoặc bằng khóa Recovery machine. Một file cũ chỉ giải mã được tới epoch mà nó chứa.

### 10.6 Cảnh báo

- Project chỉ có một Machine có quyền Admin (Recovery machine được tính).
- Config chỉ có một bản sao (chỉ đếm Machine thường đang giữ ciphertext; không đếm Recovery machine, file sao lưu, và bỏ qua Config đã archive).

### 10.7 Gỡ cài đặt

Không có lệnh riêng. Tài liệu ghi ba bước: gỡ Machine khỏi các Project với lý do `retired`; `kith agent uninstall`; xóa binary, kèm đường dẫn kho cục bộ và mục trong kho khóa nếu muốn xóa sạch.

### 10.8 Tên Machine và Member

- **Machine**: tên là slug `[a-z0-9][a-z0-9-]*`, **duy nhất trong Project**. `init` chuẩn hóa hostname (`Alice's MacBook` → `alices-macbook`). Trên macOS, hostname là ComputerName, vì hostname của kernel thường do DHCP hoặc DNS ngược cấp và có thể là địa chỉ IP. Hostname là địa chỉ IP thì tên mặc định là `machine`. Trùng tên lúc duyệt join thì Admin phải đặt `--name` khác. Hai Admin duyệt đồng thời ra cùng tên thì như Config: máy thua hiện dưới dạng `<tên>#<short hash>`, kèm cảnh báo.
- **Đổi tên được**, khác Config: Grant và log trỏ tới public key, không trỏ tới tên, và tên Machine không nằm trong file commit nào. `kith machines rename <machine> <tên mới>` do Admin hoặc chính máy đó chạy. Máy tự đổi tên thì ghi một Change vào mọi Project nó thuộc về và cập nhật tên cục bộ dùng cho các lần join sau.
- **Fingerprint** của Machine là SHA-256 của public key Ed25519, viết thành 64 chữ số hex thường. Chỗ hiện bản ngắn thì cắt từ đầu chuỗi đó.
- **Gọi Machine** ở mọi chỗ nhận `<machine>` (`--grant`, `grants`, `machines remove|rename`, `--same-grants-as`, `--replace`): theo tên, hoặc theo tiền tố fingerprint tối thiểu 8 hex; mơ hồ thì báo lỗi. Chuỗi vừa khớp tên vừa khớp tiền tố thì tên thắng. Riêng yêu cầu join đang chờ chỉ gọi theo fingerprint (mục 10.2).
- **Member**: không có `members create`. Member chỉ ra đời lúc `projects create` (Member sáng lập) và lúc duyệt join với một tên chưa có. Recovery machine luôn vào một Member Admin có sẵn. Tên là slug duy nhất trong Project; trùng đồng thời thì thêm hậu tố `#hash`. `kith members rename <member> <tên mới>` (Admin). Member không còn Machine nào vẫn nằm trong danh sách cho tới khi `members remove`.

Nguồn: [Vòng đời Machine](https://github.com/nd2204/kith/issues/11), [Tiến trình đồng bộ](https://github.com/nd2204/kith/issues/13), [Mô hình cấp, thu hồi quyền](https://github.com/nd2204/kith/issues/4), [Cài đặt và phát hành](https://github.com/nd2204/kith/issues/8), [Khởi tạo Machine và tạo Project](https://github.com/nd2204/kith/issues/31), [Lệnh CLI quản trị Grant, Member và duyệt join](https://github.com/nd2204/kith/issues/32), [ADR 0005](./adr/0005-khoi-phuc-admin-bang-recovery-machine.md).

## 11. Đồng bộ và Agent

### 11.1 Agent

- Mỗi Machine chạy một **Agent** (`kith agent`), service cấp user: LaunchAgent trên macOS, `systemd --user` trên Linux, Scheduled Task lúc đăng nhập trên Windows. Không dùng system service (khóa nằm trong kho khóa của user; không cần quyền admin khi cài).
- Agent là tiến trình **duy nhất** của kith giữ mạng; một Agent phục vụ mọi Project trên máy.
- `kith agent install` / `kith agent uninstall`. `install.sh`/`install.ps1` và `self-update` khởi động lại Agent sau khi nâng cấp binary.
  - macOS: LaunchAgent `~/Library/LaunchAgents/com.github.nd2204.kith.agent.plist` (`RunAtLoad`, `KeepAlive`), nạp bằng `launchctl bootstrap gui/<uid>`; log ra `agent.log` trong thư mục trạng thái.
  - Linux: unit `kith-agent.service` trong `$XDG_CONFIG_HOME/systemd/user` (`Restart=on-failure`), `enable` rồi `restart`; log vào journal.
  - Windows: Scheduled Task `kith-agent` (trigger lúc user đăng nhập, `InteractiveToken`, `LeastPrivilege`, không giới hạn thời gian chạy), tạo bằng `schtasks /Create /XML`.
  - `install` trỏ service tới đường dẫn thật của binary đang chạy và khởi động lại Agent nếu nó đang chạy, nên chạy lại `install` sau khi dời binary là đủ.
  - `init` (khi vừa tạo Machine, kể cả lúc `projects create` tự gọi) và `join` (khi được duyệt) hỏi "Install the Agent…? [Y/n]" nếu Agent chưa cài. Không có terminal thì không hỏi, không cài, chỉ in lời nhắc `kith agent install`. Cài thất bại thì chỉ cảnh báo: Machine vẫn dùng được không cần Agent.
- Agent không bao giờ chạy Named command.

### 11.2 Lệnh và bản sao cục bộ

- `run`, `secrets` và TUI chỉ đọc và ghi bản sao cục bộ, không cần Agent.
- Lệnh ghi xong (lệnh nào đã lưu ít nhất một Change mới vào kho) thì nudge Agent qua IPC cục bộ (`POST /nudge`); Agent không chạy thì in "not synced" kèm lời nhắc `kith agent install` hoặc `kith sync`. `kith join` được duyệt cũng nudge: Agent đã chạy từ trước (máy là Machine của Project khác, hay Agent bật ngay sau `kith init`) đồng bộ ngay với máy Admin, `hello` có cổng nên máy Admin ghi được địa chỉ và đẩy Change sang (mục 11.4); không có Agent thì `join` chỉ hỏi cài Agent, không in "not synced". Nudge đi qua IPC: HTTP với thân JSON trên Unix socket `agent.sock` 0600 trong thư mục trạng thái (Windows cũng có Unix socket; ACL của thư mục giữ nó cho user). IPC chỉ mang nudge, truy vấn trạng thái và yêu cầu join (public key và tên), **không bao giờ mang secret**. Agent thứ hai trên cùng máy thì từ chối chạy.
- **Trạng thái peer**: Agent nhớ trong bộ nhớ, với mỗi Machine đã cùng đồng bộ từ lúc Agent chạy (bên nào gọi cũng vậy): lúc nghe được gần nhất, lúc đồng bộ thất bại gần nhất kèm lỗi, và những Change nó đang giữ (head lúc xong một lần đồng bộ, cộng Change nó đã fetch hay push từ đó). Từ đó Agent đếm **số Change còn thiếu** theo từng Project: Change máy này giữ, thuộc log máy kia được nhận, mà máy kia chưa có. Chỉ biết số này sau khi chính Agent này đồng bộ trọn với máy kia một lần. `GET /peers` trên IPC trả các trạng thái đó; không mang secret. Máy kia gọi là **online** khi nghe được trong 10 phút qua (theo sổ địa chỉ hoặc Agent) và lần đồng bộ cuối của Agent với nó không thất bại. `machines list` và TUI dùng chung cách tính này; Agent không chạy hoặc là bản cũ thì chỉ dựa vào sổ địa chỉ và không có số Change còn thiếu. Không cần nâng minor giao thức.
- `--sync` (trên `run`, `secrets`, `secrets get`, `secrets download`): lệnh tự đồng bộ một lần với mọi Machine có địa chỉ trong sổ địa chỉ, cùng lúc, tối đa **3 giây**, không qua Agent; máy nào chưa xong thì vẫn đọc bản cục bộ và cảnh báo trên stderr.
- `kith sync`: đồng bộ một lần ở foreground (nối tới peer đang online, trao đổi log, thoát), cho máy không có Agent. Nó nối tới mọi Machine có địa chỉ trong sổ địa chỉ, cộng mỗi `--addr <host[:port]>` (thiếu cổng thì lấy cổng mặc định). Tiến trình in ra stderr; thất bại với mọi máy thì thoát mã khác 0.
- `kith agent` chạy Agent ở foreground cho tới khi bị ngắt; `--port` (mặc định 5484) và `--interval` (mặc định 5 phút) chỉnh được.

### 11.3 Khi nào đồng bộ

Agent đồng bộ khi khởi động, khi nhận nudge, khi một peer vừa online (theo dõi IPN bus qua LocalAPI, `NotifyInitialStatus | NotifyPeerChanges`: một node chuyển từ offline sang online), và định kỳ mỗi 5 phút (chỉnh được). Mỗi lượt là một lần đồng bộ kéo rồi đẩy (mục 11.5) với mọi Machine có địa chỉ, **cùng lúc**, nên máy offline không làm chậm máy online; phần đẩy đưa Change mới tới peer ngay trong lượt đó. Yêu cầu đến khi một lượt đang chạy thì gộp vào lượt kế tiếp.

Lúc khởi động, Agent dọn Mount (`mount.Sweep`) và Secret file (`secretfile.Sweep`) do `run` bị `kill -9` bỏ lại.

### 11.4 Peer và kết nối

- Lớp mạng v1: tailnet có sẵn (Tailscale hoặc Headscale) qua `tailscale.com/client/local`. Code đặt sau một seam `Transport` hẹp để sau này cắm `tsnet`.
- Địa chỉ peer là trạng thái mềm cục bộ, không nằm trong log Project: lấy lúc join (stable NodeID, tên MagicDNS qua `WhoIs`), các Agent báo cho nhau khi đồng bộ, đổi thành IP qua LocalAPI `Status`.
- **Sổ địa chỉ** là file `addresses.json` trong thư mục trạng thái, khóa theo public key Machine (hex): `host:port` gần nhất nối được, lúc thấy gần nhất, `hello` gần nhất, và địa chỉ nghe kể (`heard`). Bên gọi ghi địa chỉ nó đã quay số; bên nghe ghi IP nguồn của kết nối cộng cổng bên kia khai trong `hello` (không khai cổng, tức là không có Agent, thì không ghi địa chỉ). Mất file chỉ mất địa chỉ.
- **Trao địa chỉ** (minor giao thức 1): cuối mỗi lần đồng bộ, hai bên kể cho nhau địa chỉ đã nối được (có `seen`) của các Machine thuộc Project **cả hai cùng giữ**, trừ chính hai bên (`POST /addresses`, mục 11.5). Nhờ vậy hai máy cùng join qua một Admin biết nhau qua máy chung và đồng bộ trực tiếp. Địa chỉ nghe kể là **ứng viên chưa kiểm chứng**, nằm ở `heard`, không ghi vào `host:port` hay lúc thấy, nên không làm máy kia thành online và không thay địa chỉ đã nối được; địa chỉ chưa nối được thì không kể tiếp. Mỗi lượt, máy được quay số ở địa chỉ đã nối được trước, thất bại hoặc chưa có thì ở `heard`, luôn đòi đúng khóa của máy đó, nên mTLS kiểm danh tính: địa chỉ sai hay giả chỉ làm lần quay số đó thất bại. Địa chỉ đã nối được của máy này không dành cho ứng viên của máy khác. Nối được ở `heard` thì nó thành địa chỉ của máy. Thất bại thì chờ lượt sau (định kỳ, nudge, peer online); nghe được địa chỉ mới thì Agent chạy thêm một lượt ngay.
- Agent chỉ bind vào IP tailnet, ở một cổng cố định chỉnh được, mặc định **5484** (chữ "kith" trên bàn phím điện thoại). tailscaled chưa chạy thì chờ và bind lại khi IP xuất hiện; IP tailnet đổi thì đóng listener và bind lại.
- Xác thực hai chiều bằng **mTLS** với chứng chỉ tự ký từ khóa Ed25519 của Machine, đối chiếu với danh sách Machine trong log Project. `WhoIs` chỉ là kiểm tra phụ.
- Log Project đồng bộ với mọi Machine chưa bị gỡ. Log Config chỉ đồng bộ với Machine có Grant (theo bản nhìn cục bộ), trừ máy tạo Config không có Grant: nó chỉ gửi (mục 9.5). Full mesh tới mọi peer liên quan đang online.
- Mỗi lần log Project có thể vừa mang Grant tới (bên gọi kéo xong log Project, trước các log Config; bên nghe nhận `push` vào log Project), Agent và `kith sync` bọc data key cho máy mới được Grant, nên Change khóa đi luôn trong lần đồng bộ đó.
- Không có relay. Các máy không cùng online thì nhân bản bị trễ; tài liệu khuyên có một Machine luôn bật có Grant.

### 11.5 Giao thức v1

- HTTP/2 trên mTLS (TLS 1.3), ALPN `kith/1` (mục 14.4). Chứng chỉ tự ký từ khóa Ed25519 của Machine; chỉ khóa trong chứng chỉ có nghĩa, không có CA, không xét hạn. Mỗi bên chỉ nhận bên kia nếu khóa đó là Machine của một Project nó đang giữ.
- Mỗi log là một đơn vị đồng bộ. Hai bên trao đổi head, rồi fetch-by-hash đi ngược theo hash cha, theo lô. Header đọc được mà không cần giải mã.
- Một lần đồng bộ do bên gọi dẫn: **kéo rồi đẩy**. Kéo xong thì bên gọi giữ mọi Change bên kia có (tổ tiên các head của nó), nên đẩy đúng phần bên kia thiếu, không cần want/have. Bên gọi đồng bộ log Project trước, dựng lại trạng thái, rồi mới xét các log Config, nên Grant vừa đến mở được log Config ngay trong lần đó.
- Endpoint (thân JSON; Change là envelope, mục 12.2; tối đa 256 Change hoặc hash mỗi lô):
  - `POST /hello`: trao `hello` (mục 14.4) kèm cổng Agent của bên gọi.
  - `POST /addresses` (minor ≥ 1, mục 11.4): thân và kết quả cùng dạng `{"addresses": [{"machine": <public key hex>, "addr": "host:port"}…]}`; bên gọi kể địa chỉ của nó, bên nghe trả địa chỉ của nó. Bên gọi gọi sau các log, nên Machine vừa đến trong lần đồng bộ đó cũng được kể. Mỗi bên chỉ nhận địa chỉ của Machine thuộc Project nó cùng giữ với bên kể, theo bản nhìn của chính nó. Lỗi ở bước này chỉ được ghi log, không làm hỏng lần đồng bộ.
  - `POST /join`: endpoint **duy nhất** mở cho khóa chưa là Machine của Project nào bên nghe giữ (mục 10.2). Thân là id Project, secret của Invite, tên Machine, age recipient và version; trả `pending` hoặc `approved`; Invite hết hạn, bị thu hồi hay yêu cầu đã bị từ chối thì 403, quá giới hạn thì 429. Bắt tay TLS nhận mọi khóa Ed25519; bên nghe xét khóa ở từng yêu cầu, nên máy vừa được duyệt dùng được các endpoint khác ngay trên kết nối đang mở.
  - `GET /logs/<id Project>/<log>/heads`; `POST …/fetch` (danh sách hash → các envelope bên nghe có); `POST …/push` (envelope theo thứ tự cha trước con → số Change đã lưu và đã bỏ). `<log>` đặt tên như trong kho (mục 11.6).
  - Log mà một trong hai bên không được giữ (theo bản nhìn của bên nghe lúc nhận yêu cầu) trả 403; bên gọi bỏ qua log đó.
- Change nhận về được kiểm hash, chữ ký và quyền nhân quả trước khi nhập kho. Change sai cấu trúc hoặc sai chữ ký thì bị bỏ, không lưu: không gán được nó cho Machine nào. Change bị loại (sai quyền nhân quả, không giải mã được, dưới Format floor) vẫn được lưu và nhân bản. Vì vậy lúc nhập kho chỉ kiểm hash (khớp hash đã hỏi), chữ ký, đúng log và cha đã có; quyền nhân quả được xét khi dựng trạng thái từ log, và kết quả chỉ nằm trong cache (mục 12.3).
- Kho chỉ nhận một Change khi mọi Change cha đã có, nên log trên đĩa luôn khép kín theo tổ tiên: fetch đi ngược theo hash cha, rồi nhập từ cha tới con.
- Negotiation kiểu want/have để sau, khi đã đo được log lớn.

### 11.6 Kho cục bộ

- Kho đối tượng kiểu git: mỗi Change là một file bất biến đặt tên theo hash, ghi bằng file tạm rồi rename nguyên tử.
- File heads/index của từng log được khóa ngắn bằng `flock` / `LockFileEx`, cho nhiều tiến trình kith cùng ghi.
- Trạng thái tính sẵn chỉ là cache; mất thì dựng lại từ log. Kho có số schema (mục 14.5).
- Bố cục kho, dưới `<thư mục dữ liệu>/store`:
  - `schema`: số schema của kho, hiện là `1`. Số này chỉ tăng khi phần bất biến (`logs/`) đổi bố cục; bản kith gặp schema lớn hơn thì từ chối và nhắc `kith self-update`.
  - `logs/<id Project>/<log>/<hash>`: mỗi Change một file, nội dung là envelope (mục 12.2). `<log>` là `project` cho log Project, hoặc id Config dạng hex. File khóa `.lock` nằm cùng thư mục.
  - `cache/<id Project>/<log>/…`: trạng thái tính sẵn, mỗi file có version riêng. Xóa cả `cache/` không mất gì. File cache có version lạ, hoặc lệch với số Change trên đĩa, thì được dựng lại từ log.
  - `forgotten/<id Project>`: dấu Project đã quên trên máy này (`projects forget`, mục 13.1). Khi còn dấu, không log nào của Project ghi được, nên vòng đồng bộ đang dở không dựng lại Project. `join` lại Project đó thì gỡ dấu.
- **Thư mục trạng thái** (trạng thái mềm, mất không mất dữ liệu: Active config, sổ Secret file `secret-files/`, sổ địa chỉ `addresses.json`, sổ Invite `invites.json`, socket IPC `agent.sock`, cache bản mới `update.json`; Mount không cần sổ vì pid nằm trong tên file): `$XDG_STATE_HOME/kith`, mặc định `~/.local/state/kith` trên Linux; `<thư mục dữ liệu>/state` trên macOS và Windows.
- **Thư mục dữ liệu** (chứa kho, `machine.json` và file khóa dự phòng `machine.key`): `$XDG_DATA_HOME/kith`, mặc định `~/.local/share/kith` trên Linux; `~/Library/Application Support/kith` trên macOS; `%LOCALAPPDATA%\kith` trên Windows (không roaming, vì khóa Machine gắn với từng máy). Thư mục tạo với quyền 0700.

Nguồn: [Tiến trình đồng bộ](https://github.com/nd2204/kith/issues/13), [Chọn lớp mạng riêng](https://github.com/nd2204/kith/issues/2), [ADR 0006](./adr/0006-dong-bo-qua-agent-cap-user-va-mtls.md), [Agent chạy thành service cấp user](https://github.com/nd2204/kith/issues/50).

## 12. Log Change, gộp và Conflict

### 12.1 Log

- Mỗi Config, và phần thành viên, Grant, archive, Format floor của mỗi Project, là một log **Change** chỉ-thêm, dạng DAG giống git: mỗi Change do một Machine ký và trỏ tới hash của các head mà máy đó đã thấy.
- Gộp là hợp hai tập Change; trạng thái hiện tại được tính lại từ log.
- Quan hệ nhân quả do DAG quyết định. **HLC** (trong payload) chỉ dùng để xếp các Change đồng thời. HLC tăng dọc theo nhân quả.
- **HLC** gồm mili-giây Unix (u64) và bộ đếm logic (u32), so theo thứ tự đó. Change mới lấy `max(đồng hồ máy, HLC lớn nhất của các cha)`; bằng HLC cha thì bộ đếm tăng 1, đồng hồ máy đi trước thì bộ đếm về 0. Change có HLC không lớn hơn mọi cha thì bị loại.
- Trạng thái được tính bằng cách duyệt log theo thứ tự nhân quả; trong các Change đồng thời, Change có (HLC, public key tác giả, hash) nhỏ hơn đi trước.
- Branch config có log riêng, tách khỏi log root.
- Log Project không mã hóa bằng data key, chỉ nhân bản giữa các Machine trong Project.

### 12.2 Khung Change

- **Header**, khung cố định suốt kith 1.x: `format`, id Project, id Config, epoch data key, Machine tác giả, các hash cha. Sau khung là vùng extension TLV, mỗi TLV có bit `critical`.
- Header được truyền và lưu dưới dạng **byte nguyên vẹn**, không bao giờ dựng lại từ các trường đã parse.
- Payload Config: XChaCha20-Poly1305, AAD = đúng các byte của header.
- Log Config có hai loại Change, phân biệt bằng epoch trong header:
  - **Change khóa** (epoch 0) mang data key đã bọc bằng age tới một số Machine. Change đầu tiên của mọi log Config là Change khóa không cha, do đúng Machine đã ký Change tạo Config viết, chứa data key epoch 1 bọc tới mọi máy có Grant. Bọc cho máy mới và xoay epoch cũng là Change khóa, do máy có Grant viết.
  - **Change giá trị** (epoch ≥ 1) đặt hoặc xóa key, mã hóa bằng data key của epoch đó.
- `hash = SHA-256(header ‖ nonce ‖ ciphertext)`.
- Chữ ký Ed25519 của tác giả ký lên hash kèm tiền tố phân tách miền `kith/change/v1`. Log Project dùng cùng khung (byte header nguyên vẹn, hash, chữ ký), không có ciphertext, tiền tố `kith/project-change/v1`.
- Ký lại hoặc ghép lại ciphertext dưới header khác thì giải mã thất bại. Phương án ký cả trong lẫn ngoài bị loại.
- **Mã hóa nhị phân** (big-endian, cố định suốt 1.x):
  - Header: `format` u16 (≥ 1) ‖ id Project 16 byte ‖ id Config 16 byte (toàn 0 là log Project) ‖ epoch u32 (log Project luôn 0) ‖ Machine tác giả là public key Ed25519 32 byte ‖ số cha u16 ‖ các hash cha, mỗi hash 32 byte, tăng dần nghiêm ngặt ‖ độ dài vùng extension u32 ‖ vùng extension.
  - Mỗi TLV: type u16 ‖ flags u8 (bit 0 là `critical`; các bit khác để dành, ghi 0, khi đọc thì bỏ qua) ‖ độ dài u32 ‖ value. `format` 1 định nghĩa hai loại extension, đều không `critical` và chỉ có ở Change khóa. `1` Recipients: public key Ed25519 32 byte của từng Machine mà Change khóa bọc tới, tăng dần. Nhờ nó máy giữ Config biết ai đã có data key mà không cần mở stanza age (stanza X25519 không lộ người nhận). Change khóa không có extension này (ghi bởi `v0.1.0-rc`) coi như chưa bọc cho ai; máy giữ Config bọc lại một lần. `2` Epoch: epoch mới u32, đánh dấu **Change xoay** (mục 12.6). Mọi máy của Config đọc được mà không cần mở file age, kể cả máy được cấp về sau; nhờ nó tính được Change nào của máy bị thu hồi bị loại (mục 12.4) và data key nào còn lộ (mục 9.6). Bản kith không biết extension này vẫn đọc được mọi epoch, chỉ không áp dụng hai quy tắc đó.
  - Thân: nonce 24 byte ‖ ciphertext với log Config; payload rõ với log Project. `hash = SHA-256(header ‖ thân)`.
  - Chữ ký: Ed25519 lên `tiền tố ‖ hash`, không có byte phân cách; hai tiền tố khác độ dài nên không lẫn được.
  - Envelope (lưu trên đĩa và truyền đi): độ dài header u32 ‖ header ‖ độ dài thân u32 ‖ thân ‖ chữ ký 64 byte.
- **Payload log Project, format 1** (big-endian): HLC (u64 ‖ u32) ‖ số op u16 ‖ các op. Mỗi op: loại u16 ‖ độ dài u32 ‖ giá trị. Chuỗi là độ dài u16 ‖ byte UTF-8. Các loại op:
  - `1` CreateProject: salt 16 byte ‖ Format floor u16 ‖ slug.
  - `2` AddMember: id Member 16 byte ngẫu nhiên ‖ cờ u8 (bit 0 là Admin) ‖ tên. Member được gọi theo id, nên đổi tên không đụng tới Machine.
  - `3` AddMachine: public key Ed25519 32 byte ‖ id Member ‖ recipient age (`age1…`) ‖ tên.
  - `4` CreateEnvironment: id Config ngẫu nhiên 16 byte ‖ slug. Tạo Environment và root Config cùng tên; máy ký Change là máy tạo Config.
  - `5` AddGrant: id Config ‖ public key Ed25519 32 byte của Machine được Grant.
  - `6` CreateBranch: id Config ngẫu nhiên 16 byte ‖ id root Config 16 byte ‖ tên. Tên phải là tên root, `_`, rồi hậu tố (mục 5.1); root phải là root Config, không phải Branch config. Máy ký Change là máy tạo Config. Grant trên Branch config cho quyền đọc (không phải ghi) root.
  - `7` ArchiveConfig: id Config. Archive Config đó và mọi Branch config chưa archive của nó; mỗi Config nhớ hash của Change đã archive nó. Archive Config đã archive thì op không áp dụng được.
  - `8` UnarchiveConfig: id Config. Bật lại mọi Config mang cùng hash archive với Config đó. Không áp dụng được khi Config chưa archive, khi root của nó hay Project còn archive.
  - `9` ArchiveProject (rỗng): archive Project và mọi Config chưa archive, ghi hash Change này. Không áp dụng được khi Project đã archive.
  - `10` UnarchiveProject (rỗng): bật lại Project và mọi Config mang hash archive của Project. Không áp dụng được khi Project chưa archive.
  - `11` RaiseFormatFloor: Format floor mới u16. Không áp dụng được khi không lớn hơn sàn hiện tại; khi gộp, lệnh nâng đồng thời thấp hơn bị bỏ qua, nên sàn là giá trị lớn nhất. Change mang op này ghi ở sàn cũ (sàn trong quá khứ nhân quả của nó), nên mọi bản kith của Project đọc được (mục 14.2).
  - `12` RevokeGrant: id Config ‖ public key Ed25519 32 byte của Machine bị thu hồi. Không áp dụng được khi Machine không có Grant đó. Config nhớ mọi Machine từng bị thu hồi Grant trên nó (kể cả khi được cấp lại), để log Config xét Change của chúng (mục 12.4). Khi gộp, AddGrant đồng thời với một RevokeGrant cùng Config và Machine (không cái nào nằm trong quá khứ nhân quả của cái kia) bị bỏ qua, bất kể thứ tự duyệt: thu hồi thắng. Bản `v0.1.0` không biết op này nên loại Change mang nó, tức chưa thấy lệnh thu hồi cho tới khi nâng cấp (mục 21).
  - Loại op mới chỉ đi kèm `format` mới, nên với format 1, loại op lạ, giá trị thiếu hoặc thừa byte làm payload sai cấu trúc: Change bị loại. Các ticket sau thêm loại op cho tới khi phát hành v1.0.
- **Log Config, format 1** (big-endian; chuỗi như trên):
  - Thân Change khóa: HLC (u64 ‖ u32) để rõ, để mọi máy giữ Config xếp được thứ tự ‖ một file age gửi tới recipient của các máy được bọc. Bản rõ: id Config 16 byte ‖ số key u16 ‖ (epoch u32 ‖ data key 32 byte) × n. Id Config trong bản rõ phải khớp header.
  - Thân Change giá trị: nonce 24 byte ‖ ciphertext. Bản rõ: HLC (u64 ‖ u32) ‖ số op u16 ‖ các op, mỗi op loại u16 ‖ độ dài u32 ‖ giá trị. `1` Set: tên key (chuỗi) ‖ độ dài giá trị u32 ‖ giá trị. `2` Unset: tên key. `3` Flag: tên key (gắn cờ "cần xoay secret", mục 13.1). `4` Unflag: tên key. `5` Rollback: số hash u16 ‖ các hash 32 byte (Change mà rollback khôi phục giá trị, mục 13.3). `6` Reapply: hash 32 byte của Change bị loại được áp dụng lại. Một Change mang tối đa một dấu (`5` hoặc `6`) và phải có ít nhất một `set`/`unset`; sai thì Change bị loại.
  - Change giá trị hợp lệ khi: tác giả có Grant (hoặc từng có, theo quy tắc thu hồi ở mục 12.4), nằm dưới Change đầu tiên hợp lệ của log, giải mã được bằng data key của epoch với AAD là header, payload đúng cấu trúc, tên key và giá trị đúng mục 5.2. Máy chưa có data key của epoch thì để Change ở trạng thái "chưa kiểm nội dung" (mục 12.3).

### 12.3 Kiểm Change khi nhận

- Hash, chữ ký và quyền được kiểm không cần key.
- Máy có data key giải mã thử ngay lúc nhập. Máy chưa có key (vừa được Grant, hoặc đang `backup import`) đánh dấu "chưa kiểm nội dung" và kiểm khi key tới. Kết quả kiểm chỉ nằm trong cache.
- Change có chữ ký hợp lệ mà **không giải mã được** thì bị loại: vẫn là nút trong DAG, vẫn được nhân bản, nhưng không đóng góp giá trị, không tạo Conflict. TUI và `doctor` cảnh báo đích danh Machine đã ký; không có nút áp dụng lại; kith không tự thu hồi máy đó.

### 12.4 Quyền xét theo quá khứ nhân quả

- Một Change chỉ hợp lệ nếu tác giả có Grant (log Config) hoặc là Admin (log Project), **xét theo các Change cha của nó**.
- **Change khởi đầu** của log Project là Change không cha duy nhất được nhận: op đầu là CreateProject, id Project khớp khóa tác giả (mục 5.1), và sau các op của nó tác giả là Machine của một Member Admin. CreateProject ở chỗ khác, Change không cha thứ hai (kể cả do chính máy sáng lập ký), hay một Change mà một op không áp dụng được trên quá khứ nhân quả của nó (id hay tên Member, Machine trùng; Member không tồn tại) đều bị loại trọn vẹn.
- Hai Admin thu hồi lẫn nhau đồng thời: Admin thâm niên cao hơn thắng (thứ tự nhân quả trong log Project; hòa thì so HLC rồi public key).
- Grant và thu hồi cùng Grant đó đến đồng thời: thu hồi thắng.
- Change của máy bị thu hồi hoặc bị gỡ mà không nằm trong quá khứ nhân quả của lệnh đó thì bị **loại**, nhưng vẫn hiển thị ("N Changes rejected from revoked machine", trên stderr của `kith secrets`) để người có Grant áp dụng lại bằng tay (`reapply`).
- **Cách tính trong log Config** (chốt khi implement): log Config không thấy quan hệ nhân quả của log Project, nên lệnh thu hồi hiện ra trong log Config qua Change xoay mà máy giữ Config viết khi thấy nó (mục 9.6). Change của một Machine từng bị thu hồi trên Config bị loại khi có một Change xoay hợp lệ, do máy đang có Grant viết, không bọc tới Machine đó, mà Change này không nằm trong quá khứ nhân quả của Change xoay, và hoặc là đồng thời với Change xoay, hoặc nằm sau nó nhưng Machine chưa được cấp lại Grant. Vì vậy Change máy bị thu hồi ghi trước khi có Change xoay và đã tới máy xoay vẫn hợp lệ; `grants revoke` chạy trên máy giữ Config xoay ngay trong lệnh.

### 12.5 Gộp theo từng key và Conflict

- Hai Change đồng thời chạm các key khác nhau thì gộp tự động.
- Hai Change đồng thời đặt khác giá trị cho cùng một key (kể cả `set` và `unset` đồng thời) tạo một **Conflict**. kith chọn tạm giá trị theo quy tắc tất định: HLC lớn hơn thắng, hòa thì so public key Machine. `run` không bao giờ bị chặn.
- Conflict hiển thị (stderr của `run`/`get`, `kith conflicts`, cờ `conflict` của `kith secrets`, STATUS của `configs list`, huy hiệu TUI) cho tới khi có người giải bằng `secrets resolve`, rollback, hoặc KEEP ONE trong panel của key trong TUI. Kết quả là một Change mới có cha là mọi head đang xung đột.
- **Cách tính** (chốt khi implement): mỗi key là một register. Khi duyệt log, một lần ghi key (`set` hoặc `unset`) của Change hợp lệ thay mọi lần ghi key đó nằm trong quá khứ nhân quả của nó, và đứng cạnh các lần ghi đồng thời. Key có Conflict khi các lần ghi còn lại mang hơn một giá trị (`unset` tính là một giá trị); ghi đồng thời cùng giá trị không phải Conflict. Giá trị thắng tạm: HLC lớn hơn, rồi public key tác giả lớn hơn, rồi hash lớn hơn. Change bị loại, chưa kiểm hay không đọc được không ghi gì. Vì vậy mọi lần ghi key có tất cả giá trị đang tranh trong quá khứ nhân quả đều giải Conflict, kể cả `secrets set` sau khi đồng bộ; ghi key khác lên trên các head thì không. `secrets resolve` không có dấu riêng trong payload: lịch sử nhận ra nó vì có từ hai giá trị đang tranh trong quá khứ nhân quả.
- `run` cảnh báo mọi Conflict của Config đang chạy và của các key mà tham chiếu dẫn tới; `secrets get` chỉ cảnh báo Conflict trên key được đọc và các key tham chiếu dẫn tới. Branch config mang Conflict của root trên key nó kế thừa (không ghi đè); Conflict trong log branch thuộc về branch.

### 12.6 Epoch data key

- Mỗi lần xoay tạo một epoch mới; key của epoch mới bọc luôn key của epoch trước. Mọi Machine đang có Grant, kể cả máy được cấp về sau, đọc được toàn bộ lịch sử; máy đã bị thu hồi không đọc được epoch mới.
- Change ghi bằng key cũ bởi máy chưa thấy lệnh xoay vẫn được chấp nhận, miễn tác giả không bị thu hồi.
- Xoay và bọc là Change cục bộ, do tiến trình kith đầu tiên thấy lệnh thu hồi hoặc Grant thực hiện (Agent, `kith sync` hay một lệnh bất kỳ). Không có vai trò riêng.
- Hai lần xoay đồng thời tạo hai epoch đồng thời, cả hai hợp lệ. Lần ghi sau chọn epoch thắng theo HLC rồi public key; Change mới của epoch thắng bọc luôn key của epoch thua.
- **Cách tính** (chốt khi implement): Change xoay là Change khóa mang extension Epoch, số epoch là epoch lớn nhất log từng nhắc tới cộng 1; nó chứa data key mới và mọi data key mọi epoch mà máy xoay đang có, bọc tới mọi máy đọc được Config lúc đó. Hai lần xoay đồng thời nên cùng số epoch, mỗi lần một key; máy có cả hai thì giải mã bằng key nào khớp, và ghi bằng key của Change xoay có (HLC, public key) lớn hơn. Change khóa sau đó (bọc cho máy mới) mang mọi key nên bọc luôn key của epoch thua. Nếu hai lần xoay đồng thời mỗi lần còn bọc tới một máy đã bị thu hồi thì Config vẫn ở trạng thái chờ xoay (mục 9.6) và máy giữ Config tiếp theo xoay lại. Một máy tính là đã được bọc (mục 9.4) khi có Change khóa hợp lệ ghi nó trong Recipients mà mọi Change xoay nằm trong quá khứ nhân quả của Change khóa đó (hoặc chính là nó); nhờ vậy máy được cấp lại sau khi bị thu hồi được bọc lại cả epoch mới.

Nguồn: [Mô hình ghi và gộp](https://github.com/nd2204/kith/issues/5), [Ràng buộc tác giả vào Change](https://github.com/nd2204/kith/issues/14), [Tiến trình đồng bộ](https://github.com/nd2204/kith/issues/13), [ADR 0003](./adr/0003-log-change-co-chu-ky-dang-dag.md).

## 13. Lịch sử, rollback và archive

### 13.1 Giữ lịch sử vĩnh viễn

- v1 không có compaction, không có purge, không xóa thật Config hay Project. Log được giữ đầy đủ trên mọi Machine giữ chúng.
- Mọi giá trị từng được `set` nằm vĩnh viễn trong lịch sử và đọc được bởi mọi Machine có Grant, hiện tại và tương lai. Tài liệu ghi rõ. Lỡ ghi nhầm secret thì cách duy nhất là xoay ở nguồn.
- **Cờ "cần xoay secret"**: gắn tự động khi thu hồi hoặc gỡ Machine `lost`, hoặc bằng tay qua `secrets flag`. Ai có Grant cũng ghi được `flag`/`unflag` (đều là Change trong log Config). Cờ hết khi có một `set` key đó nằm sau cờ theo nhân quả. Rollback và `reapply` không tính là `set`. **Cách tính** (chốt khi implement): cờ tự động là chính Change xoay (mục 12.6): nó gắn cờ mọi key có giá trị do một lần ghi trong quá khứ nhân quả của nó; key ghi đồng thời với Change xoay không bị gắn. `flag`/`unflag` là op Flag/Unflag trong Change giá trị; `unflag` (như `set`) gỡ các cờ nằm trong quá khứ nhân quả của nó. `kith secrets` hiện cờ `rotate`; Branch config mang cờ của root trên key nó kế thừa. `secrets flag --all` gắn cờ mọi key trong log của chính Config. Không có cờ cho cả Config. Khi cờ được gắn, tài liệu nhắc chạy lại các Named command xuất (mục 16).
- `doctor` và TUI hiện số Change và dung lượng từng log; `doctor` cảnh báo vàng khi một log vượt 50.000 Change hoặc 50 MB (chỉnh được bằng cấu hình cục bộ), kèm lời khuyên mở issue.
- Change bị loại và Change không đọc được được giữ mãi và vẫn nhân bản. "Dismiss" trong TUI chỉ là đánh dấu cục bộ. Không có GC.
- Muốn bỏ dữ liệu khỏi một máy thì gỡ Grant hoặc gỡ Machine.
- **Quên Project trên máy này** (`kith projects forget <project> [--yes]`): xóa log và cache của Project khỏi kho cục bộ, cùng Active config và các Invite còn hạn của máy này cho Project đó. Không ghi Change nào, không nhân bản đi đâu: nó chỉ hứa về máy đang chạy lệnh, nên không phải xóa theo nghĩa của [ADR 0009](./adr/0009-giu-lich-su-vinh-vien-archive-thay-cho-xoa.md). Khóa Machine, `machine.json` và các Project khác giữ nguyên; Mount và Secret file để `Sweep` dọn như cũ.
  - Trước khi xóa, in hệ quả (số Config, số Change, dung lượng; các Machine khác vẫn giữ bản sao, cùng Recovery machine và file `backup export`; secret đã lộ thì xoay ở nguồn) rồi hỏi xác nhận, `--yes` để bỏ qua.
  - Từ chối khi máy này là Machine Admin cuối cùng mà Project còn Machine khác; lỗi chỉ cách `members promote` hoặc `machines remove`. `--force` không bỏ qua quy tắc này.
  - Project còn Machine khác thì máy này vẫn là Machine của Project trong log của họ; lời nhắc gợi ý `machines remove <máy này> --retired`. Peer đồng bộ tới thì nhận 403 như với log máy không giữ, hoặc bị từ chối ở `hello` nếu hai máy không còn chung Project nào.
  - Slug được giải phóng trên máy này: `projects create` cùng slug tạo Project mới với id mới, và `kith.yaml` trỏ slug đó dùng được ngay.
  - Không có `configs forget` hay `environments forget`: dọn một Config khỏi máy vẫn là thu hồi Grant hoặc archive.

### 13.2 Xem lịch sử

- `kith secrets history <KEY>`: dòng thời gian của một key. Mỗi dòng: short hash, thời điểm HLC, Machine tác giả kèm nhãn Member, loại thao tác (`set`, `unset`, `resolve`, `rollback`, `reapply`, `flag`, `unflag`). Nhánh đồng thời từng gây Conflict được đánh dấu. Key là tham chiếu thì ghi chú "value is a reference" và chỉ sang key nguồn.
- Trên Branch config: dòng thời gian hiệu lực, ghép log branch và log root theo HLC, có cột nguồn (`dev_alice` / `↳ dev`). Ghép chỉ để hiển thị.
- `kith configs log [config]`: kiểu `git log`, mỗi Change một dòng, chỉ có tên key bị chạm; xen vào (hiện mờ) các mốc liên quan từ log Project: Grant/thu hồi trên Config, xoay epoch, archive.
- `kith projects log [project]`: log Project đầy đủ.
- Giá trị che mặc định, `--reveal` để hiện. Thứ tự: topo của DAG, Change đồng thời xếp theo HLC rồi public key.
- Change bị loại hiện mờ với nhãn `rejected`; Change không đọc được hiện `unreadable (format N)`, không có tên key.
- Short hash kiểu git: tối thiểu 7 ký tự hex, tự dài thêm khi trùng. Không có cú pháp tương đối kiểu `HEAD~2`.
- **Cách hiển thị** (chốt khi implement):
  - Cả ba lệnh in **mới nhất trước** như `git log`: ngược thứ tự duyệt (topo, đồng thời theo HLC rồi public key). Hai log ghép (branch và root; Config và mốc Project) xen theo HLC, mỗi log giữ thứ tự riêng; HLC của hai log không có quan hệ nhân quả nên thứ tự giữa chúng chỉ gần đúng. Change không đọc được không có HLC, khi ghép đứng ở HLC của cha mới nhất.
  - Short hash có cùng độ dài trong một lần in: ngắn nhất (≥ 7) mà phân biệt mọi Change của các log được in (với `configs log` là log Config cộng log Project).
  - Tác giả in dạng `máy (member)`; Machine không còn trong Project thì in fingerprint 12 ký tự.
  - `secrets history`: cột `HASH TIME MACHINE [SOURCE] OP VALUE NOTE`. `resolve` là lần ghi có từ hai giá trị đang tranh trong quá khứ nhân quả và không có lần ghi đồng thời. NOTE `conflict` đánh dấu lần ghi từng đứng cạnh một lần ghi đồng thời khác giá trị (đã giải hay chưa). Cờ do Change xoay gắn hiện là `flag` với NOTE `key rotation`. Change bị loại mà giải mã được vẫn hiện, NOTE `rejected`; Change không giải mã hay không đọc được không gắn được vào key nào nên chỉ hiện ở `configs log`. Key là tham chiếu thì stderr ghi chú các key nguồn (`project.config.KEY`). Key chưa từng được ghi thì lỗi, exit 1. `rollback`/`reapply` là lần ghi của Change mang dấu payload của mục 13.3 (kể cả khi nó giải Conflict), NOTE `rolled back to <hash>` / `reapplied <hash>`.
  - `configs log [config]` (hoặc `-c`): mỗi dòng `hash  thời điểm  máy (member)  mô tả`; Change giá trị chỉ có tên key gom theo thao tác (`set A, B; unset C`); Change khóa là `first data key for …`, `wrap the data key to …` hay `rotate the data key to epoch N for …`. Mốc Project có tiền tố `project:`: tạo Config, Grant/thu hồi trên Config, archive/unarchive Config, root của nó hay Project. Mốc Project và Change bị loại in mờ khi stdout là terminal.
  - `projects log [project]` (hoặc `-p`): cùng dạng dòng, đủ mọi op.
  - `--json` (ổn định suốt 1.x): `secrets history` là object `{config, key, references, events}`, event `rollback`/`reapply` có `target` (hash đầy đủ của các Change dấu trỏ tới); `configs log` và `projects log` là mảng, mỗi phần tử có `hash`, `short`, `parents`, `time` (vắng khi không có HLC), `author {machine, member, fingerprint}`, `status`, `reason`, `format`; `configs log` thêm `log` (`config`/`project`), `kind` (`value`, `key`, `rotation`, `project`, rỗng khi không đọc được), `keys [{op, key}]`, `wrapped`, `epoch`, `ops`. Không bao giờ có giá trị trừ `secrets history --reveal`.

### 13.3 Rollback và reapply

- **Rollback** là một Change thường gồm `set`/`unset`, kèm dấu `rollback` trong payload trỏ tới hash Change nguồn ("rolled back to a1b2c3d"). Không xóa hay viết lại lịch sử. Ai có Grant thì rollback được.
- Phạm vi:
  - Một key: `kith secrets rollback <KEY> [--to <change>]`. Không có `--to` thì về giá trị liền trước của key theo thứ tự hiển thị.
  - Cả Config: `kith configs rollback <config> --to <change>`. "Trạng thái tại X" tính từ quá khứ nhân quả của X. Ghi **một** Change chứa toàn bộ khác biệt.
  - Theo thời điểm: `--at <time>` (tập Change có HLC ≤ t luôn đóng theo nhân quả), tính trên bản sao cục bộ.
- Mọi rollback in phần khác biệt rồi hỏi xác nhận; `--yes` để bỏ qua.
- **Conflict**: Change rollback có cha là mọi head hiện tại nên giải Conflict của các key nó chạm. Rollback cả Config ghi tường minh mọi key đang Conflict, kể cả khi giá trị đích trùng giá trị thắng tạm; CLI báo "resolves N conflicts". Hai máy rollback đồng thời thì thành Conflict bình thường.
- **Cờ**: rollback không gỡ cờ. Giá trị đích từng bị gắn cờ thì Change rollback tự gắn lại cờ cho key đó trong cùng Change; CLI và TUI cảnh báo trước ("STRIPE_KEY: restoring a value flagged for rotation"), không chặn.
- **Branch config**: rollback trên branch chỉ ghi vào log branch. Rollback về lúc key đang kế thừa nghĩa là `unset` override (kế thừa giá trị **hiện tại** của root); CLI nói rõ. `configs rollback` trên branch chỉ đụng override; rollback root không đụng override của branch.
- `--to` không nhận Change bị loại. `kith secrets reapply <change>` ghi một Change mới với các key của Change bị loại, đánh dấu `reapply`. Quy tắc cờ như rollback.
- Rollback khôi phục chuỗi thô (`${...}`), không phải giá trị đã resolve.
- Log Project không có rollback; Grant và archive có lệnh ngược riêng.
- **Chốt khi implement**:
  - Dấu là op `5` Rollback (danh sách hash) và `6` Reapply (một hash) trong Change giá trị, thêm vào format 1 (không nâng format; bản `v0.1.0` loại Change mang chúng). `set` trong Change có dấu không gỡ cờ.
  - `--to <change>` nhận tiền tố hash từ 4 ký tự hex, trùng nhiều Change thì lỗi. `--at` nhận RFC 3339 hoặc giờ địa phương `2006-01-02 15:04:05`; dấu trỏ tới các head của tập Change có HLC ≤ t. Không có Change nào ≤ t thì lỗi.
  - "Giá trị liền trước" của `secrets rollback <KEY>`: lần ghi hợp lệ gần nhất (theo thứ tự duyệt) cho key giá trị khác giá trị đang dùng; không có thì là "chưa có" trước lần ghi đầu (rollback thành `unset`, dấu trỏ tới cha của Change ghi đầu). Key chưa từng được ghi thì lỗi.
  - Key đã có đúng giá trị đích và không Conflict thì bỏ qua; không còn key nào thì lỗi, không ghi Change.
  - "Giá trị từng bị gắn cờ": so theo chuỗi giá trị của key. Cờ bằng tay (`flag`) gắn cho các giá trị đang dùng trong quá khứ nhân quả của nó; Change xoay gắn cho **mọi** giá trị từng ghi trong quá khứ của nó, vì máy bị thu hồi đọc được cả lịch sử.
  - `reapply` nhận mọi Change bị loại mà máy này giải mã được (không chỉ Change của máy bị thu hồi), ghi lại các `set`/`unset` của nó.
  - Phần khác biệt in lên stderr, chỉ tên key (`set A`, `unset C`, kèm `resolves its conflict` hay, trên branch, `inherit <root>'s current value`), không in giá trị. Xong thì stdout in `rolled back <config> to <hash>: N keys, resolves M conflicts`.

### 13.4 Archive

- Chỉ Admin archive/unarchive được, bằng Change trong log Project: `kith configs archive|unarchive <config>`, `kith projects archive|unarchive <project>`, `kith configs list --archived`. Archive Environment chính là archive root Config của nó; không có lệnh `environments archive`.
- Archive root Config thì archive luôn các Branch config của nó; archive Project thì archive mọi Config.
- Unarchive chỉ bật lại những gì bị archive bởi đúng Change đó. Không unarchive được Branch config khi root còn archive, hay Config khi Project còn archive.
- Log Project chỉ xét quyền Admin và trạng thái archive (op 7–10, mục 12.2). Việc tạo Environment trong Project đã archive, hay Branch config từ root đã archive, do CLI từ chối chứ log không loại: Change tạo Config đồng thời với lệnh archive vẫn hợp lệ, nên mọi máy hội tụ về cùng một tập Config.
- Với Config đã archive: `run`, `use`, `secrets set/unset`, `download`, `upload` và rollback từ chối, exit khác 0, chỉ cách unarchive (lệnh đầu tiên cần chạy: `projects unarchive`, rồi unarchive root, rồi chính Config đó). `secrets get`, `kith secrets` (liệt kê), xem lịch sử và `backup export` vẫn chạy. Config đã archive không được tính khi chọn "Config duy nhất của Project" (mục 5.4).
- Máy offline chưa thấy lệnh archive vẫn chạy bình thường; Change ghi vào Config đã archive vẫn hợp lệ và hiện lại khi unarchive.
- Nhân bản, Grant, xoay key, cờ và Conflict hoạt động như thường. Ngoại lệ duy nhất: bỏ cảnh báo "chỉ còn một bản sao".
- `doctor` liệt kê các Setup và Active config đang trỏ tới Config đã archive.

Nguồn: [Compaction và giữ lịch sử](https://github.com/nd2204/kith/issues/24), [Xem lịch sử và rollback](https://github.com/nd2204/kith/issues/25), [ADR 0009](./adr/0009-giu-lich-su-vinh-vien-archive-thay-cho-xoa.md).

## 14. Tương thích phiên bản

### 14.1 `format` và extension

- `format` là số nguyên tăng dần, chỉ báo cách mã hóa payload và nghĩa của extension; không đổi khung header. Loại extension mới chỉ đi kèm một `format` mới.
- Extension lạ có bit `critical` thì Change coi như không đọc được; không có `critical` thì bỏ qua.
- Tiền tố chữ ký `kith/change/v1` và `kith/project-change/v1` đánh version cho khung hash và chữ ký, cố định suốt 1.x; đổi chúng là lên kith 2.

### 14.2 Format floor

- Bản mới **không tự ghi** `format` mới. Nó ghi theo **Format floor** của Project.
- Admin nâng sàn bằng `kith projects upgrade` (Change trong log Project; loại Change này có từ v1.0). Sàn áp dụng cho log Project và mọi Config, chỉ tăng; hai lần nâng đồng thời thì lấy giá trị lớn hơn. Machine của Admin phải ghi được format đó.
- Lệnh liệt kê Machine chưa gỡ theo ba nhóm (ready / not ready / never seen) dựa trên `hello` gần nhất, rồi bắt xác nhận. Không chặn cứng.
- `kith projects upgrade [-p <project>] [--to <format>] [--yes]`: mặc định nâng tới format cao nhất bản đang chạy ghi được; `--to` lớn hơn mức đó hoặc không lớn hơn sàn hiện tại thì từ chối. Nhóm dựa trên trường `format` trong `hello` gần nhất ở sổ địa chỉ: chính máy chạy lệnh luôn ready; máy chưa có trong sổ là never seen. Không có terminal mà thiếu `--yes` thì không nâng.
- Change có format dưới sàn mà quá khứ nhân quả chứa lệnh nâng sàn thì bị loại (vẫn hiển thị, áp dụng lại được). Change đồng thời với lệnh nâng vẫn hợp lệ.
  - Log Project: sàn mà một Change phải theo là sàn tính trên quá khứ nhân quả của nó, trước các op của chính nó.
  - Log Config không trỏ tới log Project, nên lệnh nâng không bao giờ nằm trong quá khứ nhân quả của một Change Config. Thay vào đó, Change Config dưới sàn hiện tại bị loại khi nó là con cháu (trong log Config) của một Change có format cao hơn nó: tác giả đã thấy format mới ngay trong log đó. Lịch sử ghi trước lệnh nâng vẫn hợp lệ.
- Mọi lệnh ghi theo sàn: Change log Project, Change khóa (kể cả Change đầu của log Config) và Change giá trị đều mang `format` bằng Format floor của Project.
- Bản kith không ghi được format của sàn thì từ chối ghi vào Project đó và nhắc `kith self-update`; đọc và `run` vẫn chạy. Agent và `kith sync` vẫn nhân bản Project đó, nhưng không bọc data key cho máy mới.

### 14.3 Máy cũ gặp Change không đọc được

- Vẫn lưu và nhân bản. Trạng thái tính trên phần log khép kín nhân quả, bỏ Change đó **và mọi Change con cháu**. Config đóng băng như lúc offline: cũ nhưng nhất quán, `run` không bị chặn. Lệnh đọc Config đó (`run`, `secrets`, `secrets get`, `download`…) cảnh báo một lần trên stderr ("config "dev" has 1 change written by a newer kith; using it as it was before them"), kèm lời nhắc `kith self-update`.
- Log Project xử lý giống vậy; máy cũ có thể chưa thấy lệnh thu hồi mới (chấp nhận được, vì máy bị thu hồi không có data key epoch mới). `doctor` cảnh báo đỏ.

### 14.4 Giao thức đồng bộ

- Major trong ALPN (`kith/1`). Không có major chung thì TLS bắt tay thất bại; `doctor` báo lỗi đích danh peer.
- Endpoint `hello` trao version kith, dải minor giao thức `[min, max]` và `format` cao nhất đọc được. Hai bên dùng minor chung cao nhất; kết quả lưu vào sổ địa chỉ mềm (trường `minor`, cả bên gọi lẫn bên nghe). Không có minor chung thì bên gọi dừng lần đồng bộ đó với lỗi "no common protocol minor". Bản hiện tại nói minor `[0, 1]`: minor 1 thêm `POST /addresses` (trao địa chỉ peer, mục 11.4, 11.5); với peer chỉ nói minor 0 thì đồng bộ như cũ, không trao địa chỉ.
- Minor chỉ được thêm (endpoint mới, trường tùy chọn); bỏ hay đổi nghĩa phải lên `kith/2`.
- Chính sách: mọi bản 1.x đọc được mọi `format` cũ và nói chuyện được với nhau. Không có quy tắc "N-1 minor". Điểm cắt cứng duy nhất là Admin nâng sàn.

### 14.5 Định dạng khác

- Kho cục bộ có số schema: bản mới tự migrate; bản cũ gặp schema mới hơn thì dựng lại cache (Change là file bất biến), không được thì từ chối và nhắc `self-update`.
- File `backup export` và mã Invite có trường version; gặp version lạ thì từ chối kèm "requires kith ≥ vX".
- `kith.yaml` có `version: 1`.

Nguồn: [Tương thích phiên bản](https://github.com/nd2204/kith/issues/20), [ADR 0008](./adr/0008-tuong-thich-phien-ban-bang-khung-header-co-dinh-va-format-floor.md).

## 15. TUI

`kith` không kèm tham số mở TUI Bubble Tea. Khi stdin hoặc stdout không phải terminal, `kith` in help như trước. Máy chưa có Project thì TUI mở thẳng màn hình join (mục 15.6), kèm lời nhắc `kith projects create` cho ai muốn lập Project mới. Bản nháp tham khảo: nhánh [`prototype/tui-redesign`](https://github.com/nd2204/kith/tree/prototype/tui-redesign/prototypes/tui-redesign) ([`screens.txt`](https://github.com/nd2204/kith/blob/prototype/tui-redesign/prototypes/tui-redesign/screens.txt)). Giao diện tiếng Anh.

### 15.1 Bố cục và phím

- Không có cột panel cố định. Từ trên xuống: header, box thân (tab trên viền), box Activity, thanh phím. Header và thanh phím là dòng chữ trần; phần có nội dung (thân, panel phải, Activity) mỗi phần một box viền bo tròn, tiêu đề nằm trên viền trên. Box nhận phím sáng viền màu nhấn (màu chữ `kith`), box khác viền xám; chỉ đổi màu, không đổi nét. Không có panel thì box thân nhận phím, có panel thì box panel; Activity không bao giờ sáng. Bảng nổi (chép mã, Named command) nổi trên cùng và nhận phím, nên khi nó mở không box nào bên dưới sáng, chỉ viền bảng nổi màu nhấn.
- Header: `kith │ [p] <Project> › [c] <Config>`: mỗi tên đứng sau phím đổi nó, như hàng tab. Sau tên Config: `↳ <root>` với Branch config, `● active` khi đó là Active config, huy hiệu của Config, rồi `[r] run` mở bảng Named command (mục 15.5; ghi `on <Active config>` khi Config đang xem không phải Active config). Bên phải là máy này là ai (`<Member>@<Machine> · <Admin|Member>`), số peer online và lần đồng bộ cuối; terminal hẹp bỏ dần theo thứ tự ở mục 15.5, Project, Config và `[r] run` luôn hiện. Config trên header là **Config đang xem**: tab Secrets hiện secret của nó, tab Machines hiện ai đọc được nó.
- Tab nằm trên viền trên của box thân: `╭─ [1] Secrets ── [2] Machines ─╮`, tên tab kèm phím mở nó, tab đang mở màu nhấn, tab kia mờ. Tab không hiện số dòng; huy hiệu chỉ cho việc cần người xử lý (`◆N` khi có máy xin join). Hàng tab không nói gì về Named command: chúng ở header (`[r] run`, mục 15.5).
- Thân là một danh sách chiếm cả bề ngang. `enter` trên một dòng mở **panel phải**, một box riêng cạnh box thân, tiêu đề và `esc back` trên viền trên; danh sách co lại bên trái và vẫn thấy dòng đang mở; `esc` đóng panel. Mọi màn hình phụ (chi tiết key, Conflict, lịch sử, log, xác nhận rollback, máy, duyệt join, chọn Config/Project) mở trong panel phải, không mở cửa sổ đè. Riêng bảng Named command là bảng nổi (mục 15.5).
- Activity là dải hai dòng luôn hiện trên thanh phím: hai sự kiện mới nhất của phiên TUI (khác log Project và log Config). `L` mở rộng dải tại chỗ để xem thêm, bấm lại để thu. Không có tab Activity. Dải là một box, tiêu đề và gợi ý trên viền (`╭─ Activity ── L more ─╮`); mỗi sự kiện một dòng: biểu tượng theo loại (`✓` ghi từ máy này, `⇅` đồng bộ và Change máy khác viết vừa tới, kể cả khi Agent đồng bộ ngầm (`⇅ 1 Change from alpha in shop/dev`; Config mới đọc được lần đầu thì không báo), `⚠`/`✖`/`⟳` việc mới cần người xử lý như huy hiệu, `✗` lỗi, `·` ghi chú), nội dung, giờ `HH:MM` ở cuối dòng.
- Thanh phím: bên trái là phím của màn hình đang ở trước, bên phải là phím chung (`s sync`, `L activity`, `q quit`) và thông báo bản mới; phím màu cyan, việc nó làm mờ. Thiếu chỗ thì bỏ phím chung trước, rồi bỏ nguyên phím từ cuối, không cắt giữa chữ. Màn hình đang hỏi (nhập chữ, xác nhận, unset) chỉ hiện phím của nó.
- Phím chung: `1`/`2` hoặc `tab` đổi tab, `j/k` di chuyển, `enter` mở panel, `esc` đóng panel hoặc quay lại màn hình trước trong panel, `c` chọn Config đang xem, `p` chọn Project (dòng cuối của bảng là `+ join a project with an invite`, mục 15.6), `s` đồng bộ (như `kith sync`, chạy nền, kết quả vào Activity), `L` mở rộng Activity, `r` bảng Named command (khi panel phải đóng; trong panel lịch sử `r` là rollback), `A` bật hiện Config/Project đã archive (mờ, nhãn `archived`; ẩn mặc định), `q` thoát ở mọi màn hình không nhập chữ.
- Tab Secrets: `v`/`V` hiện giá trị (một key/tất cả), `e` sửa, `a` thêm, `d` unset (hỏi lại), `enter` mở panel của key, `h` lịch sử key, `H` log của Config, `R` reapply Change bị loại.
- Lịch sử/log (trong panel phải) hiện mỗi Change hai dòng: sau short hash là việc nó làm (thao tác và giá trị trên lịch sử key, nội dung Change trên log), dòng mờ bên dưới là lúc nào, máy nào, `↳ <root>`, ghi chú và trạng thái (trạng thái khác `valid` màu vàng). Không cắt: dòng dài xuống dòng thụt dưới hash, giá trị bẻ theo ký tự, dòng mờ chỉ xuống dòng giữa các mục; cuộn theo Change, luôn hiện trọn Change đang chọn. Mục HISTORY trong panel của key dùng cùng cách. Phím: `j/k`, `v`, `enter` xem các key một Change chạm, `r` rollback về Change đang chọn (xác nhận có diff và cảnh báo cờ, cũng trong panel), `R` reapply Change `rejected`, `esc` quay lại. `R` ở tab Secrets mở log của Config chứa Change bị loại, con trỏ trên Change bị loại mới nhất: reapply từng Change sau khi xem, không reapply hàng loạt.
- Trên lịch sử key của Branch config, dòng `↳ <root>` là Change của root: `r`/`R` trên dòng đó làm trên root, xác nhận ghi rõ tên Config. Dòng `project:` trong log không rollback được.

### 15.2 Config

- `c` mở panel chọn Config: cây Config, mỗi root một dòng, Branch config thụt dưới root (`├─`/`└─`), kèm huy hiệu. `enter` đổi Config đang xem; **không** đổi Active config. Active config có dấu `●`, đổi bằng `space` trong panel này (tương đương `kith use`).
- Bảng key: cột cờ một ký tự bên trái (`⚠` Conflict, `⟳` cần xoay), `KEY · <số key>`, `VALUE`, và cột `FROM` chỉ ở Branch config: key kế thừa ghi `↳ dev` (tên key mờ), key ghi đè ghi `override`. Giá trị ẩn tới khi `v`/`V`, trừ giá trị chỉ gồm tham chiếu: tham chiếu hiện nguyên `${...}` vì không chứa secret; giá trị trộn tham chiếu với chữ khác vẫn bị ẩn. Tiêu đề bảng mờ (không đậm, vì đậm là dòng đang chọn), kẻ một đường mảnh bên dưới dài bằng bảng; bảng Machines cũng vậy, đường ngăn dòng `you` với các máy khác là nét đứt `┄`. Màu: tên key ở dòng đang chọn in đậm; giá trị ẩn mờ, giá trị đã hiện màu chữ thường; tham chiếu màu tím; dòng key kế thừa mờ cả dòng, `override` màu chữ thường. TUI hiện lần đồng bộ cuối của từng Config: lần gần nhất máy này nói chuyện với một Machine khác cũng được đọc Config đó (theo `Seen` trong `addresses.json`).
- Sửa, thêm, unset trong TUI ghi Change đúng như `kith secrets set`/`unset`, và nudge Agent ngay sau mỗi lần ghi. Giá trị nhiều dòng không sửa trong TUI: TUI nhắc dùng `kith secrets set --from-file`.
- Panel của key: tên key và nguồn (Config này hoặc root nó kế thừa), giá trị (ẩn tới khi `v`; giá trị dài xuống dòng theo bề ngang panel, giữ đủ từng ký tự kể cả dấu cách, không cắt), Conflict nếu có (mục 15.3), lịch sử ngắn bên dưới.

### 15.3 Việc cần người xử lý

- Huy hiệu trên Config (header và cây Config): `⚠N` Conflict, `⟳` thu hồi đang chờ xoay khóa, `✖N` Change bị loại, `no Grant`.
- Banner đầu tab Secrets: Conflict; Change bị loại kèm `R`; chờ xoay khóa kèm số key cần xoay; key thiếu so với `requires`; Config đóng băng. Mỗi banner một dòng: biểu tượng màu, việc cần xử lý, phím để xử lý mờ ở bên phải (bỏ phím khi không đủ chỗ).
- Conflict xử lý trong panel của key: KEEP ONE liệt kê các giá trị đang tranh kèm Machine và thời điểm, đánh dấu giá trị `run` đang dùng, lựa chọn "enter a new value…"; `enter` giữ giá trị đang chọn.
- Cảnh báo cấp Project: chỉ một Machine Admin; Config chỉ một bản sao (chỉ một Machine đọc được); Agent không chạy. Hiện mờ dưới banner của tab Secrets, mở đầu bằng `·`. Thanh phím hiện "kith vX available".
- Huy hiệu tính trên log riêng của Config, như `kith configs list`; banner tính trên Config như máy này đọc (Branch config gồm cả Conflict, cờ và Change bị loại của root trên các key nó kế thừa), như `kith secrets`.
- Mọi sự kiện ghi vào Activity, cả khi một lần đọc lại (đồng bộ, làm mới định kỳ) làm xuất hiện Conflict, Change bị loại hay chờ xoay khóa mới.

### 15.4 Machines và cấp quyền

- Header ghi số peer online `● N/M peers` (M là các Machine khác của Project, `○` khi không máy nào online); hàng tab ghi `◆N` sau `[2] Machines` khi có máy xin join (mục 15.1).
- Tab Machines liệt kê máy của Project. Dòng đầu luôn là máy này (`★ <Machine> you`, Member và vai trò), ngăn với các dòng khác; tiếp theo là máy đang xin join, rồi dòng `+ invite a machine` (chỉ Admin, mục 15.6), rồi các máy còn lại. `★` và `you` màu accent, tên máy ở dòng đang chọn in đậm, Member mờ, `Admin` in đậm. Màu trạng thái: `●` online xanh, `○` offline mờ, `◆` xin join vàng, `✕` đã thu hồi đỏ.
- Mỗi dòng: tên, Member, trạng thái (online, số Change còn thiếu, offline từ bao giờ, đã thu hồi, đang xin join, version kith khi peer chạy bản cũ), và **một cột `READS <Config đang xem>`** (✓ hoặc ·; `⟳` khi máy đã thu hồi còn chờ xoay khóa Config đó). `space` cấp hoặc thu hồi Config đang xem cho máy trên dòng (Change có chữ ký Admin). Không hiện số Grant, không dùng ma trận Machine × Config.
  - Trạng thái theo mục 11.2: `online · in sync` khi số Change còn thiếu là 0, `online · N behind`, `offline 2d ago · N behind`, `never seen`; không biết số Change còn thiếu thì bỏ phần đó. `revoked` (`✕`) khi mọi Grant máy từng có đều đã bị thu hồi. Version `kith X` màu vàng khi peer chạy bản cũ hơn máy này. Online/offline đổi theo lần làm mới định kỳ (5 giây) đọc lại Agent.
  - `READS` ghi `✓` khi máy có Grant trên Config đó, `↳` mờ khi nó chỉ đọc Config đó vì là root của một Branch config nó có Grant, `⟳ rotate` khi Grant đã bị thu hồi mà khóa chưa xoay. `space` cấp khi máy chưa có Grant trên chính Config đó (như `grants add`), thu hồi khi có (như `grants revoke`). Cả hai đều hiện màn hình xác nhận trong panel phải trước khi ghi, để bấm nhầm không cấp hay thu hồi gì: cấp ghi máy sẽ đọc và ghi Config nào (kèm root nếu là Branch config nó chưa đọc được), thu hồi ghi hệ quả như `grants revoke` in ra (xoay data key, số key bị gắn cờ); `y` mới ghi, phím khác hủy.
- `enter` trên một máy mở panel: Member và vai trò, trạng thái, version, địa chỉ Agent (`host:port` trong sổ địa chỉ; là tên MagicDNS khi máy này từng quay số theo tên), fingerprint đầy đủ; Grant trong Project dạng cây Config như mục 15.2, `[x]`/`[ ]`, `space`, `enter` hoặc `x` bật/tắt (di chuyển bằng `↑`/`↓` hoặc `j`/`k`; thanh phím ghi `↑↓ move` và `⏎/␣`, tiêu đề ghi `⏎/␣`, `j`/`k` và `x` không hiện; cấp và thu hồi đều hỏi lại). Trên dòng `you` cây chỉ để xem và trông khác hẳn: không có ô `[x]`/`[ ]` và con trỏ, Config có Grant đánh `✓` (xanh), Config không có Grant đánh `·` và mờ cả dòng, tiêu đề ghi `read only`.
- `enter` (hoặc `y`) trên máy đang xin join mở panel duyệt: `WhoIs` (user và host trên tailnet), địa chỉ nó gọi tới, version, lúc xin, fingerprint đầy đủ để đối chiếu với người xin. Mục APPROVE AS: "new Member <tên>" (mặc định tên máy xin; `enter` trên dòng đang chọn để đổi tên), rồi các Member có sẵn (Member của chính máy này mờ, không chọn được, mục 10.2; Member Admin ghi `gives Admin`). Mục GRANTS: "no Grants" hoặc "same Grants as <Machine>" (các máy đang có Grant). `enter`/`space` chọn, `y` duyệt như `machines approve --member <m> [--same-grants-as <máy>] --yes`, `n` từ chối như `machines deny`. Chọn Member Admin thì panel ghi rõ duyệt là trao quyền Admin. "also remove Machine X" thuộc [Gỡ Machine](https://github.com/nd2204/kith/issues/53). Máy mới xin join được ghi vào Activity (`◆`).
- `i` (chỉ Admin; thanh phím ghi `i invite`) hoặc `enter` trên dòng `+ invite a machine` tạo Invite (mục 15.6).
- Mọi thao tác ở tab này có lệnh CLI tương ứng (mục 9.4, 10.2).

### 15.5 Named command

- Named command là phụ trong TUI: header ghi sau Config đang xem `[r] run` như mọi phím khác của header (`[p]`, `[c]`), kèm số lệnh (`[r] run · 5 commands`), hoặc `● N running` khi có lệnh đang chạy. Khi Config đang xem không phải Active config, ghi Config lệnh sẽ chạy với: `[r] run on dev · 5 commands` (thay cho chữ mờ `run: dev` trước đây). Terminal hẹp bỏ dần, theo thứ tự: số lệnh, lần đồng bộ, số peer, máy này là ai, `on dev`; Project, Config và `[r] run` luôn hiện.
- `r` mở bảng nổi giữa màn hình: các Named command kèm mô tả, chạy với Active config; lệnh vi phạm `environments` hoặc thiếu key trong `requires` hiện mờ kèm lý do và không chạy được.
- `enter` chạy lệnh **không thoát TUI**: output trong session nhúng (PTY, mục 7.8) chiếm bảng. Nhiều session cùng lúc, `[`/`]` để chuyển, `x` để dừng và đóng, `esc` về danh sách lệnh, `esc` lần nữa (hoặc `r` ở danh sách) ẩn bảng; session vẫn chạy khi bảng ẩn.
- Bảng danh sách: tiêu đề `Commands · run with <Config>`, có `●` khi Config đó là Active config; dưới là hai cột, lệnh bên trái, SESSIONS bên phải; bảng hẹp (dưới 70 cột) chỉ hiện cột đang dùng. `tab` (hoặc `←`/`→`) chuyển cột; bảng mở lại ở cột dùng lần trước, `esc` từ một session về cột SESSIONS ngay trên session đó.
  - Cột lệnh: dòng đầu là bộ lọc (`/ filter`); mỗi lệnh một dòng (tên, mô tả; lệnh không chạy được ghi mờ `⊘ runs only in prd; dev is in dev` hoặc `⊘ missing KEY, …`), trước tên là `●` khi đang chạy, `●2` khi chạy hai bản. `enter` luôn chạy thêm một bản: một lệnh chạy được nhiều bản cùng lúc.
  - `/` lọc: gõ chữ để giữ các lệnh có tên **hoặc mô tả** chứa nó, không phân biệt hoa thường, phần khớp được tô; trong lúc gõ mọi chữ (kể cả `j`, `k`, `r`, `x`) vào bộ lọc, `↑`/`↓` di chuyển, `enter` chạy lệnh đang chọn, `esc` xóa bộ lọc. Chạy xong thì bộ lọc được xóa. Bộ lọc còn đó (không gõ nữa) thì `esc` xóa nó trước, `esc` lần nữa mới ẩn bảng.
  - Cột SESSIONS: `●` đang chạy, `○` đã kết thúc kèm `exit N`; bản thứ hai trở đi của cùng một lệnh đánh số (`debug #2 · dev`). `enter` mở session, `x` dừng và đóng nó.
- Trong session, hàng trên cùng liệt kê mọi session (đang xem tô đảo màu), session đã kết thúc ghi cách nó kết thúc ngay trên nhãn: `○ migrate · dev · exit 0`. `enter` trên session mở nó, `x` trên session đóng nó. Không chạy được (Secret file bị từ chối, thiếu Grant…) thì lỗi hiện ngay trong bảng và vào Activity.
- Trong session, mọi phím khác `[` `]` `x` `esc` đi vào lệnh, kể cả `r` (hot reload của `flutter run`), `q`, `s`, `!` và Ctrl-C; dán (bracketed paste) cũng vậy. Bốn phím đó không gõ được vào lệnh, điều chấp nhận được vì Named command điển hình (`flutter run`, `fastlane`) không cần chúng; lệnh cần gõ chúng thì chạy bằng `kith run`. Lệnh đã kết thúc không nhận phím. Kích thước terminal của session theo bảng, đổi khi cửa sổ đổi.
- Activity ghi lúc chạy (`Started debug with dev`), lúc dừng bằng `x`, và lúc lệnh tự kết thúc (`✗` khi khác `exit 0`).

### 15.6 Invite và join

Bản nháp: nhánh [`prototype/tui-invite`](https://github.com/nd2204/kith/tree/prototype/tui-invite/prototypes/tui-invite) ([`screens.txt`](https://github.com/nd2204/kith/blob/prototype/tui-invite/prototypes/tui-invite/screens.txt), biến thể D).

- **Tạo Invite (Admin)**: `i` ở tab Machines, hoặc `enter` trên dòng `+ invite a machine` (ngay sau máy đang xin join; cột trạng thái ghi `N live invites from you · the last expires in <thời gian còn lại>` hoặc `no live invites`). Máy không phải Admin không thấy dòng này, thanh phím không có `i`; bấm `i` chỉ ghi vào Activity rằng chỉ Admin mời được máy. Invite cho Project đang xem.
- Panel phải `Invite to <Project>`, bước 1 **VALID FOR**: `1 hour`, `24 hours` (con trỏ sẵn ở đây, ghi `default`), `7 days`; `enter` tạo, như `kith invite --ttl`. Hạn khác thì dùng CLI. Dòng mờ dưới cùng: Invite dùng được nhiều lần tới khi hết hạn và tự nó không cấp gì. Còn Invite còn hạn (tạo từ lần mở panel trước hay bằng CLI) thì mục LIVE hiện ngay ở bước này và `x` thu hồi như ở bước 2: đóng panel rồi vẫn quay lại thu hồi được.
- Bước 2, sau khi tạo:
  - **CODE**: mã trên **một dòng**, tràn thì cắt bằng `…`, không bao giờ xuống dòng (kéo chuột chép mã đã bẻ dòng sẽ gãy). Chép bằng `y`: popup nhỏ nổi trên panel cho chọn `invite code` (mặc định, dòng đầu) hoặc `kith join <code>`; `enter` chép, `esc` hủy. Chép qua OSC 52 (đi được qua SSH khi duyệt từ xa) **và** clipboard của hệ điều hành (`pbcopy`, `clip.exe`; Linux theo màn hình đang dùng: `wl-copy`, rồi `xclip`, `xsel`; Terminal.app không nhận OSC 52). kith gọi thẳng các lệnh này, không dùng thư viện (`internal/clipboard`). Không có clipboard hệ điều hành (SSH vào máy không có màn hình) hay lệnh lỗi thì Activity ghi mã chỉ gửi qua terminal và lý do. Tiêu đề mục đổi thành `✓ copied`, Activity ghi đã chép gì. Dưới mã: `On the new computer, run: kith join <code>`, thời gian còn lại (một đơn vị, làm tròn xuống: ngày, dưới 1 ngày thì giờ, dưới 1 giờ thì phút, dưới 1 phút thì giây, như `expires in 6d`, `expires in 23h`; ghi thời gian còn lại thay vì giờ hết hạn vì dễ đọc hơn) và "usable several times".
  - **LIVE**: số Invite còn hạn máy này đã tạo cho Project và thời gian còn lại tới khi cái cuối cùng hết hạn (`invites.json` chỉ giữ hash nên không hiện lại được mã cũ; đây không phải `invite list`). `x` thu hồi tất cả, như `kith invite --revoke`: panel hỏi lại (mã đã gửi đi thôi dùng được, yêu cầu đang chờ vẫn ở đó tới khi duyệt hay từ chối, không ghi gì vào log), `y` thu hồi, `n` hủy (gợi ý chỉ ghi `n` thay vì "any other key", nhưng phím khác cũng hủy, như mọi câu hỏi y của TUI); Activity ghi số Invite đã thu hồi. Thu hồi xong panel đóng, vì mã đang hiện không còn dùng được.
  - **REQUESTS**: `waiting for the new computer to run kith join…` cho tới khi có máy xin join Project này (làm mới định kỳ 5 giây), rồi liệt kê `◆ <tên> · asked <bao lâu>`; `enter` mở panel duyệt join của yêu cầu mới nhất (mục 15.4), `esc` từ đó quay về Invite.
  - `n` về bước 1 để tạo mã mới; mã vừa tạo vẫn còn hạn.
- Agent không chạy: panel mở đầu bằng cảnh báo vàng (máy mới không gọi tới được, `kith agent install`), vẫn tạo mã như CLI; cổng lấy như CLI (mục 10.2).
- Activity ghi lúc tạo Invite (`✓ Invite to <Project>, valid for <hạn đã chọn>`), lúc chép và lúc thu hồi.
- **Join từ TUI**: máy chưa có Project (kể cả chưa `init`) mở `kith` là thấy màn hình `Join a project`, một box chiếm cả thân, không có `esc back` vì không có gì bên dưới: ô dán mã (nhận cả `kith join <mã>` dán nguyên lệnh, một dòng, cuộn ngang), lời nhắc mã do Admin tạo bằng `i` hay `kith invite`, và lời nhắc `kith projects create <slug>`. Màn hình này không có gì bên dưới nên `esc` không làm gì, và `q` là một ký tự của mã: thoát bằng `ctrl+c`. Máy đã có Project thì mở cùng màn hình trong panel phải từ dòng `+ join a project with an invite` cuối bảng `p`.
  - `enter`: như `kith join`, gồm cả `init` khi máy chưa có khóa; tên Machine là hostname chuẩn hóa, không hỏi (Admin đổi được lúc duyệt). Mã hỏng, hết hạn, bị từ chối thì lỗi đỏ ngay dưới ô, sửa và `enter` lại.
  - Chờ duyệt: Admin được hỏi (`host:port`), tên máy này, **fingerprint đầy đủ** để đọc cho Admin đối chiếu, `◆ waiting for the Admin to approve · asked <bao lâu>`; hỏi lại mỗi 2 giây. `esc` thôi chờ, yêu cầu vẫn chờ tới khi Invite hết hạn (dán lại cùng mã để chờ tiếp).
  - Được duyệt: TUI chuyển sang Project vừa join, panel `✓ Joined <Project> as <Machine> · member <Member>` và hỏi cài Agent (giải thích Agent đồng bộ nền và chạy khi đăng nhập): `y` cài như `kith agent install`, `n` để sau (Activity nhắc `kith agent install`). Agent đã chạy thì bỏ qua bước này. Activity ghi lúc gửi yêu cầu và lúc join xong.

Nguồn: [Bố cục TUI Bubble Tea](https://github.com/nd2204/kith/issues/9), [Làm lại phần nhìn và tương tác của khung TUI](https://github.com/nd2204/kith/issues/115), [TUI: tạo và thu hồi Invite](https://github.com/nd2204/kith/issues/124), cùng các mục TUI của [Mô hình ghi và gộp](https://github.com/nd2204/kith/issues/5), [Vòng đời Machine](https://github.com/nd2204/kith/issues/11), [Compaction](https://github.com/nd2204/kith/issues/24), [Rollback](https://github.com/nd2204/kith/issues/25).

## 16. CI và deploy

- Runner CI và nền tảng deploy **không phải Machine** và không cần biết tới kith. Một Machine tin cậy đọc Config rồi **xuất một chiều** vào secret store của nền tảng (CircleCI context, Railway variables).
- Việc xuất là một Named command nối `kith secrets download --format env|json` (stdout) vào CLI của nền tảng (`railway variables --set`, `circleci context store-secret`). Không có connector tích hợp sẵn, không có cờ lọc key (mỗi app/service là một Project).
- Chỉ xuất khi người chạy lệnh; Agent không giữ token nền tảng và không tự đẩy. kith không theo dõi bản đã xuất. Giá trị đã xuất nằm ngoài mô hình thu hồi; đây là đánh đổi được chấp nhận.
- Secret dạng file cho CI (khóa `.p8`) xuất qua base64 trong dòng shell; trên máy chạy kith thì dùng `files:`.
- Máy dùng chung trong tailnet (Mac build, runner tự host) là Machine bình thường, `join` qua Invite, gán vào Member theo vai trò. Mac headless: `kith sync` trước mỗi job, hoặc bật auto-login để Agent chạy.
- Tài liệu có một recipe cho CircleCI và một cho Railway.

Nguồn: [CI và deploy nhận secret thế nào](https://github.com/nd2204/kith/issues/18).

## 17. Cài đặt, phát hành, nâng cấp

### 17.1 Build

- goreleaser trên GitHub Actions khi push tag `v*`. Mỗi release có archive theo OS/arch, `checksums.txt`, `checksums.txt.minisig`, `install.sh`, `install.ps1`. Tên archive không mang version (`kith_<os>_<arch>.tar.gz`, Windows là `.zip`) để `releases/latest/download/<tên>` luôn trỏ đúng. goreleaser tạo release nháp; workflow kiểm chữ ký bằng key ghim và thử `install.sh` trên bản nháp rồi mới công bố. Quy trình: [docs/releasing.md](releasing.md).
- `CGO_ENABLED=0` cho `darwin/{amd64,arm64}`, `linux/{amd64,arm64}`, `windows/amd64`. Binary static, chạy cả trên musl/Alpine. Windows arm64 để sau.

### 17.2 Ký

- minisign ký `checksums.txt`, trusted comment là `kith <tag>`. Binary ghim **hai** public key: key đang dùng (private key trong secret của Actions) và key dự phòng (offline, không bao giờ vào CI).
- Lộ hoặc mất key đang dùng: ký bằng key dự phòng một release ghim cặp mới. Mất cả hai thì người dùng cài lại bằng `install.sh`.

### 17.3 Cài

- `curl -fsSL https://github.com/nd2204/kith/releases/latest/download/install.sh | sh`. Script đính kèm từng release. Ghim phiên bản: `sh -s -- --version vX.Y.Z`.
- Cài vào `~/.local/bin/kith`, không sudo; đổi bằng `KITH_INSTALL_DIR`. Thư mục chưa trong `PATH` thì in dòng cần thêm, không sửa file rc.
- `irm …/install.ps1 | iex` cài vào `%LOCALAPPDATA%\Programs\kith`, thêm vào PATH user (HKCU), không cần admin.
- Script bắt buộc kiểm SHA-256; chỉ kiểm chữ ký khi máy có `minisign`, không có thì in hướng dẫn kiểm thủ công.
- Script khởi động lại Agent nếu đã cài và đang chạy; không tự cài Agent (việc của `init`/`join`). Tên service ở [docs/releasing.md](releasing.md#agent).
- `KITH_RELEASES_URL` đổi gốc tải (mirror, test); mặc định `https://github.com/nd2204/kith/releases`. Windows ghim bản bằng `& ([scriptblock]::Create((irm …/install.ps1))) -Version vX.Y.Z`.

### 17.4 Nâng cấp

- `kith self-update [--version vX]`: tải, **luôn** kiểm chữ ký bằng hai key ghim, thay binary nguyên tử, khởi động lại Agent. Windows: đổi tên exe đang chạy trước khi ghi đè. Binary không nằm ở chỗ `install.sh` cài (ví dụ `go install`) thì từ chối và chỉ cách nâng cấp phù hợp.
  - Tải từ `KITH_RELEASES_URL` như script cài: không `--version` thì `latest/download/`, có thì `download/<tag>/`. Trusted comment của chữ ký phải là `kith <tag>` đúng bản được hỏi, nên release cũ có chữ ký thật bị đưa thay vẫn bị từ chối. Sau đó kiểm SHA-256 của archive theo `checksums.txt` đã ký, lấy `kith` (`kith.exe` trong `.zip` trên Windows) ra.
  - "Chỗ `install.sh` cài" là `KITH_INSTALL_DIR`, mặc định `~/.local/bin` (Windows `%LOCALAPPDATA%\Programs\kith`), so sau khi giải symlink. Cài vào thư mục khác thì chạy `self-update` với `KITH_INSTALL_DIR` trỏ đúng thư mục đó.
  - Binary mới ghi cạnh binary cũ rồi rename đè. Windows: exe cũ đổi thành `kith.exe.old`, lần `self-update` sau xóa.
  - Không `--version` mà bản `latest` cũ hơn bản đang chạy thì không làm gì (nhắc `--version` nếu thật sự muốn hạ). Bản đang chạy đúng là bản đích thì báo đã cài.
  - Agent đã cài thì `self-update` gọi lại `agent install` với binary mới (khởi động lại service). Thất bại chỉ cảnh báo: binary đã thay xong.
- Agent hỏi release `latest` tối đa mỗi 24 giờ, lưu cache cục bộ `update.json` (bản mới nhất và lúc hỏi) trong thư mục trạng thái. Agent không gọi GitHub API mà tải `checksums.txt` và chữ ký của `latest/download/` rồi đọc tag từ trusted comment: tin bản mới là có chữ ký, chạy được với mirror qua `KITH_RELEASES_URL`, và không vướng giới hạn rate của API. Hỏi thất bại thì thử lại sau 1 giờ. `kith version` in "kith vX is available; run `kith self-update`." ra stderr khi cache có bản mới hơn; TUI hiện ở footer, `doctor` nhắc, cùng đọc cache này. Không tự cập nhật, không telemetry. Lệnh thường không bao giờ chạm internet.
- Tắt: `update_check: false` trong `settings.yaml` (thư mục config của user: `$XDG_CONFIG_HOME/kith`, mặc định `~/.config/kith` trên Linux; `~/Library/Application Support/kith` trên macOS; `%APPDATA%\kith` trên Windows), hoặc `KITH_NO_UPDATE_CHECK=1` (khác rỗng và khác `0`). Agent chạy dưới service không nhận biến môi trường của shell, nên `settings.yaml` là cách tắt bền. `settings.yaml` hỏng thì coi như tắt và ghi lỗi vào log Agent. Tắt rồi thì `version` cũng không nhắc nữa. Tên `settings` tránh trùng với Config.

### 17.5 Version và kênh

- SemVer, tag `vX.Y.Z`. Bản thử `-rc.N`, đánh dấu prerelease, `latest` không trỏ vào. Không có nightly.
- `kith version` in version, commit, ngày build.
- Release notes tiếng Anh: tóm tắt viết tay trong `docs/releases/vX.Y.Z.md` (bản `-rc.N` dùng chung file của `vX.Y.Z`, thiếu file thì workflow từ chối) + changelog tự sinh nhóm theo prefix. Mục **Compatibility** bắt buộc khi đổi giao thức hoặc định dạng: ghi minor giao thức mới, `format` mới, có nên chạy `kith projects upgrade` không.

### 17.6 Nền tảng

- macOS và Linux: tier 1. Windows: tier 2 (CI test và build trên `windows-latest`, mọi release có bản Windows, lỗi chỉ có trên Windows không chặn release).
- macOS không codesign, không notarize ở v1 (file tải bằng `curl` không có cờ quarantine).
- `go install` chạy được nhưng không được hỗ trợ chính thức.

Nguồn: [Cài đặt và phát hành kith không cần Go](https://github.com/nd2204/kith/issues/8), [ADR 0007](./adr/0007-ky-release-bang-minisign-hai-khoa-ghim.md).

## 18. `kith doctor`

`doctor` gom mọi kiểm tra sức khỏe; TUI hiện cùng các tín hiệu đó ở nơi tương ứng.

| Mức | Kiểm tra |
|---|---|
| Lỗi | Lệch major giao thức với một peer (đích danh Machine và version nếu từng thấy qua `hello`). |
| Đỏ | Log Project đang đóng băng do Change không đọc được. |
| Cảnh báo | Agent không chạy. |
| Cảnh báo | Change chưa đồng bộ với peer nào sau N giờ. |
| Cảnh báo | Project chỉ có một Machine có quyền Admin. |
| Cảnh báo | Config chỉ có một bản sao (bỏ qua Config đã archive). |
| Cảnh báo | Config đang đóng băng ("viewing an older state, run `kith self-update`"). |
| Cảnh báo | Change không giải mã được (đích danh Machine đã ký); Change bị loại từ máy đã thu hồi. |
| Cảnh báo | Key gắn cờ cần xoay; thu hồi đang chờ xoay khóa. |
| Cảnh báo | Setup hoặc Active config trỏ tới Config đã archive. |
| Cảnh báo | Khóa Machine lưu ở file 0600 vì không có kho khóa. |
| Vàng | Một log vượt 50.000 Change hoặc 50 MB. |
| Cảnh báo | Config thua do tạo trùng tên đồng thời (`<tên>#<hash>`), chờ Admin archive. |
| Thông tin | Peer chạy bản kith cũ hơn; Format floor có thể nâng (gợi ý `kith projects upgrade`); có bản kith mới (gợi ý `self-update`). |

## 19. Bề mặt CLI

### 19.1 Quy ước CLI chung

- **stdout chỉ chứa dữ liệu người dùng hỏi**. Lỗi, cảnh báo, tiến trình đều ra stderr.
- **Lỗi dùng sai lệnh** là lỗi bắt được trước khi lệnh chạy: thiếu hoặc thừa tham số, cờ lạ, cờ thiếu giá trị hoặc giá trị sai kiểu (`--pick abc`), lệnh con lạ (`kith secrets frob`, `kith nope`). kith in lên stderr, theo kiểu git/gh: một dòng lỗi do kith viết, phần Usage của lệnh gần nhất (dòng `Use`, lệnh con nếu có, cờ; không có đoạn mô tả dài của `--help`), rồi gợi ý `--help`. stdout để trống.
  ```
  kith: secrets get: missing <KEY>
  Usage:
    kith secrets get <KEY> [flags]
  Flags:
    ...
  Run 'kith secrets get --help' for more.
  ```
  Thiếu tham số thì `missing <tên>`, thừa thì `unexpected argument "B"`, tên tham số lấy từ dòng `Use` của lệnh; lệnh con lạ thì `unknown command "x"`, gần giống lệnh có thật thì gợi ý `did you mean "secrets"?`. Lệnh mà thiếu tham số là hợp lệ thì không phải lỗi: `kith run` mở bộ chọn, `kith secrets` liệt kê, `kith projects` (nhóm lệnh không kèm lệnh con) in help ra stdout.
- **Mã thoát**: 0 thành công; 1 lỗi khi chạy lệnh (key sai mẫu, Config không tồn tại, thiếu Grant…), in `kith: <lỗi>` lên stderr, không kèm Usage; 2 lỗi dùng sai lệnh. Ngoại lệ là `kith run`, truyền nguyên mã thoát của tiến trình con (mục 7.2), và `esc` ở bộ chọn là 130.
- **Nhóm lệnh theo danh từ dùng số nhiều**: `projects`, `environments`, `configs`, `secrets`, `machines`, `members`, `grants`. Động từ đứng riêng ở cấp đầu: `init`, `setup`, `run`, `use`, `invite`, `join`, `sync`, `recover`, `doctor`. `conflicts` là ngoại lệ, đứng ở cấp đầu, giống `secrets` không kèm lệnh con thì liệt kê.
- **Chọn Project**: mọi lệnh làm việc trên một Project nhận `-p/--project <slug>`. Thứ tự: `-p` > `KITH_PROJECT` > `kith.yaml` gần nhất > Project duy nhất máy biết (nếu máy chỉ biết một). Không ra được thì báo lỗi kèm danh sách Project. Trong tiến trình con của `run`, `KITH_PROJECT` vốn trỏ đúng Project đang dùng nên không xung đột.
- **Gọi Machine** theo tên hoặc tiền tố fingerprint (mục 10.8).
- **`--json`** trên mọi lệnh liệt kê và lệnh đọc. Schema ổn định suốt 1.x, chỉ được thêm trường.
- Lệnh ghi vào log Project là local-first như mọi Change, chạy được offline. Ngoại lệ: `machines pending|approve|deny` cần Agent cục bộ đang chạy.

### 19.2 Lệnh liệt kê

| Lệnh | Cột |
|---|---|
| `machines list` | NAME, MEMBER, FINGERPRINT (ngắn), STATUS (`online` / `offline 3d` / `pending join` / `recovery`), VERSION, LAST SYNC. Máy đã gỡ ẩn mặc định, `--removed` để hiện. STATUS, VERSION và LAST SYNC lấy từ sổ địa chỉ và Agent (mục 11.2): `online` nghĩa là nghe được trong 10 phút qua và lần đồng bộ cuối không thất bại; STATUS thêm `· N behind` khi máy kia còn thiếu Change, `--json` có `behind` khi Agent biết số đó. Yêu cầu join đang chờ trong Agent cục bộ hiện với `pending join`. |
| `members list` | NAME, ROLE (`admin` / –), MACHINES (số lượng) |
| `projects list` | NAME, ROLE (`admin` nếu máy này ký được Change Admin, không thì –), CONFIGS (số Config chưa archive), MACHINES (số lượng), STATUS (`active`, hoặc `archived` với Project đã archive). Chỉ các Project máy này giữ log; `--archived` để hiện Project đã archive. |
| `configs list` | NAME, ENVIRONMENT, INHERITS (root nếu là branch), GRANTS (số máy), STATUS (huy hiệu như TUI: `⚠2 conflicts` (Conflict trong log của chính Config đó), `⟳ rotation pending`, `no grant`, `archived`). `--archived` để hiện Config đã archive. |
| `secrets` | KEY, VALUE (che), SOURCE, FLAGS (mục 8) |
| `grants list` | MACHINE, MEMBER, CONFIG. Lọc bằng `--machine`, `--member`, `-c`. |
| `machines pending` | FINGERPRINT, REQUESTED NAME, WHOIS, AGE (mục 10.2) |

### 19.3 Danh sách lệnh

Cột "Nguồn" chỉ ticket đã chốt lệnh.

| Lệnh | Mục | Nguồn |
|---|---|---|
| `kith` | TUI | #9 |
| `kith init` | 10.1 | #8, #13, #31 |
| `kith setup` | 6.4 | #7 |
| `kith run [name] [-- args]`, `kith run -- <cmd>` | 7 | #6, #7, #9 |
| `kith use <config>`, `kith use --all <config>` | 5.4 | #7, #10 |
| `kith secrets get/set/unset` | 8 | #5 |
| `kith secrets` (liệt kê key) | 8 | #32 |
| `kith secrets set --from-file [--base64]` | 8 | #26 |
| `kith secrets download`, `kith secrets upload` | 8 | #6, #10 |
| `kith secrets resolve`, `kith conflicts` | 12.5 | #5 |
| `kith secrets flag/unflag` | 13.1 | #24 |
| `kith secrets history/rollback/reapply` | 13 | #25 |
| `kith configs log/rollback` | 13 | #25 |
| `kith configs archive/unarchive`, `kith configs list [--archived]` | 13.4 | #24 |
| `kith configs create` | 10.1 | #31 |
| `kith environments create` | 10.1 | #31 |
| `kith projects create [--member] [--environments]` | 10.1 | #31, #84 |
| `kith projects forget <project> [--yes]` | 13.1 | #100 |
| `kith projects list [--archived]` | 19.2 | #100 |
| `kith projects log`, `kith projects archive/unarchive` | 13 | #24, #25 |
| `kith projects upgrade` | 14.2 | #20 (ticket viết `kith project upgrade`; #32 chốt số nhiều) |
| `kith invite [-p] [--ttl] [--revoke]`, `kith join <mã>` | 10.2 | #13, #32 |
| `kith machines pending/approve/deny` | 10.2 | #32 |
| `kith grants add/revoke <machine>\|--member <m> <config>…\|--all [--same-as]`, `kith grants list` | 9.4 | #9, #32 |
| `kith machines remove`, `kith machines create --recovery` | 10 | #11 |
| `kith machines rename`, `kith machines list [--removed]` | 10.8, 19.2 | #32 |
| `kith members remove` | 10.3 | #11 |
| `kith members promote/demote`, `kith members rename`, `kith members list` | 9.3, 10.8, 19.2 | #32 |
| `kith recover` | 10.4 | #11 |
| `kith backup export/import` | 10.5 | #11 |
| `kith agent [--port] [--interval]`, `kith agent install/uninstall` | 11.1, 11.2 | #13 |
| `kith sync [--addr <host[:port]>]`, cờ `--sync` | 11.2 | #13 |
| `kith doctor` | 18 | nhiều ticket |
| `kith self-update`, `kith version` | 17 | #8 |
| `kith completion` | | #10 |

Biến môi trường: `KITH_PROJECT` (chọn Project), `KITH_CONFIG` (chọn Config), `KITH_INSTALL_DIR` (cài đặt, và chỗ `self-update` chấp nhận thay binary), `KITH_RELEASES_URL` (gốc tải của script cài, `self-update` và Agent), `KITH_NO_UPDATE_CHECK`. Biến inject cho tiến trình con: `KITH_PROJECT`, `KITH_CONFIG`, `KITH_ENVIRONMENT`, `KITH_MOUNT`.

## 20. Yêu cầu phi chức năng

- **Offline**: `run`, `secrets get/set`, lịch sử, rollback và TUI chạy được khi không có mạng và khi Agent chết.
- **Không lộ secret ra ngoài ý muốn**: không ghi secret vào repo (Mount ngoài repo; Secret file chỉ ghi vào đường dẫn đã gitignore); IPC không mang secret; file secret luôn 0600 / ACL chỉ user; stdout của `run` chỉ dành cho tiến trình con.
- **Bảo mật mạng**: Agent chỉ bind IP tailnet; mọi kết nối mTLS từ khóa Machine; client lạ chỉ chạm endpoint `join` với Invite.
- **Không chạm internet** ngoài kiểm tra bản mới của Agent (tắt được) và `self-update`. Không telemetry.
- **Nền tảng**: macOS, Linux (glibc và musl) tier 1; Windows tier 2. Binary static, không CGO.
- **Quy mô dự kiến**: một Change cỡ 0,5–1 KB; Config đổi 20 lần mỗi tuần thì 5 năm cỡ 5 MB. Ngưỡng xem lại: 50.000 Change hoặc 50 MB mỗi log.
- **Ngôn ngữ**: CLI, TUI, thông báo và release notes tiếng Anh; spec tiếng Việt.

## 21. Hạn chế đã chấp nhận

- Thu hồi không lấy lại được giá trị máy đã giữ; kith chỉ xoay data key và gắn cờ.
- Giá trị đã xuất sang CI/deploy nằm ngoài mô hình thu hồi.
- Mọi giá trị từng ghi nằm vĩnh viễn trong lịch sử; không có purge.
- Không audit được việc đọc.
- Không có relay: các máy không cùng online thì nhân bản bị trễ.
- Máy chạy bản cũ có thể đóng băng Config và chưa thấy lệnh thu hồi mới cho tới khi nâng cấp.
- Setup viết cho Unix không chạy trên Windows.
- Không có lịch sao lưu tự động.

## 22. Điểm để ngỏ cho implement

Các ticket đã chốt mọi quyết định khó đảo ngược và toàn bộ bề mặt CLI. Chỉ còn các tham số dưới đây; chúng dễ đảo ngược nên người implement tự chọn giá trị khi làm tới.

**Tham số implement tự chọn** (đã chốt là có, chưa chốt giá trị): số giờ N cho cảnh báo chưa đồng bộ.

**Đã chốt khi implement**: thư mục dữ liệu và bố cục kho (mục 11.6); mã hóa nhị phân của header, TLV và envelope (mục 12.2); chi tiết HLC, payload log Project và cách gắn id Project với máy sáng lập (mục 5.1, 12.1, 12.2, 12.4); payload log Config, nơi đặt data key đã bọc (Change khóa), extension Recipients ghi máy đã được bọc, và mẫu tên key (mục 5.2, 9.4, 12.2); thư mục trạng thái mềm theo từng hệ điều hành (mục 11.6); cổng mặc định của Agent là 5484, endpoint và trình tự kéo rồi đẩy, sổ địa chỉ (mục 11.4, 11.5); định dạng mã Invite, giới hạn 5 yêu cầu join đang chờ mỗi Invite, `join` hỏi lại mỗi 2 giây, IPC qua `agent.sock` (mục 10.2, 11.2, 11.5); timeout của `--sync` là 3 giây, service của Agent và nudge (mục 11.1–11.3). Kiểm tra bản mới qua `checksums.txt` có chữ ký thay vì GitHub API, cache `update.json`, `settings.yaml` và chỗ `self-update` chấp nhận (mục 17.4). Op `11` RaiseFormatFloor, quy tắc sàn cho log Config, `projects upgrade --to`, cảnh báo Config đóng băng và trường `minor` trong sổ địa chỉ (mục 12.2, 14.2–14.4). Gộp theo register từng key, thứ tự giá trị thắng tạm, cột của `kith conflicts` và `secrets resolve --pick` (mục 8, 12.5). Op `12` RevokeGrant, extension `2` Epoch đánh dấu Change xoay, cách log Config loại Change của máy bị thu hồi, trạng thái chờ xoay, số epoch khi xoay đồng thời, op `3` Flag / `4` Unflag và cách tính cờ "cần xoay secret" (mục 9.6, 12.2, 12.4, 12.6, 13.1). Op `5` Rollback / `6` Reapply, cách chọn giá trị liền trước, `--at` và cách nhận giá trị từng bị gắn cờ (mục 12.2, 13.3). Trạng thái peer trong Agent, `GET /peers`, cửa sổ online 10 phút và cách đếm số Change còn thiếu (mục 11.2, 15.4). Minor giao thức 1 với `POST /addresses`, trường `heard` trong sổ địa chỉ và thứ tự quay số địa chỉ đã nối được rồi tới ứng viên (mục 11.4, 11.5, 14.4).

## 23. Nguồn

**Ticket** (comment kết luận là nguồn của quyết định):

- [Chọn lớp mạng riêng cho kith](https://github.com/nd2204/kith/issues/2) · [research/network-layer.md](https://github.com/nd2204/kith/blob/research/network-layer/research/network-layer.md)
- [Khảo sát mô hình Doppler và các tool secret local-first](https://github.com/nd2204/kith/issues/3) · [research/doppler-model.md](https://github.com/nd2204/kith/blob/research/doppler-model/research/doppler-model.md)
- [Mô hình cấp, thu hồi quyền Config và mã hóa end-to-end](https://github.com/nd2204/kith/issues/4)
- [Mô hình ghi và gộp xung đột khi nhân bản secret](https://github.com/nd2204/kith/issues/5)
- [Inject secret cho công cụ cần file (Flutter dart-define-from-file)](https://github.com/nd2204/kith/issues/6)
- [Định dạng file Setup và Named command](https://github.com/nd2204/kith/issues/7)
- [Cài đặt và phát hành kith không cần Go](https://github.com/nd2204/kith/issues/8)
- [Bố cục TUI Bubble Tea của kith](https://github.com/nd2204/kith/issues/9)
- [Kế hoạch chuyển từ vet45_env sang kith](https://github.com/nd2204/kith/issues/10)
- [Vòng đời Machine: gỡ máy, mất máy và khôi phục khi mất hết Admin](https://github.com/nd2204/kith/issues/11)
- [Tiến trình đồng bộ: daemon hay theo lệnh](https://github.com/nd2204/kith/issues/13)
- [Ràng buộc tác giả vào Change khi mã hóa trước rồi ký](https://github.com/nd2204/kith/issues/14)
- [CI và deploy nhận secret thế nào](https://github.com/nd2204/kith/issues/18)
- [Tương thích phiên bản giao thức và định dạng Change giữa các Machine](https://github.com/nd2204/kith/issues/20)
- [Compaction và giữ lịch sử log Change](https://github.com/nd2204/kith/issues/24)
- [Xem lịch sử và rollback secret](https://github.com/nd2204/kith/issues/25)
- [Secret dạng file ghi ra đường dẫn cố định](https://github.com/nd2204/kith/issues/26)
- [Khởi tạo Machine và tạo Project, Environment, Config](https://github.com/nd2204/kith/issues/31)
- [Lệnh CLI quản trị Grant, Member và duyệt join](https://github.com/nd2204/kith/issues/32)

**ADR**: [0001](./adr/0001-machine-la-recipient-quyen-trong-du-lieu-kith.md) Machine là recipient · [0002](./adr/0002-age-x25519-va-ed25519.md) age X25519 và Ed25519 · [0003](./adr/0003-log-change-co-chu-ky-dang-dag.md) Log Change dạng DAG · [0004](./adr/0004-moi-app-mot-project-setup-khong-bien-doi-key.md) Mỗi app một Project · [0005](./adr/0005-khoi-phuc-admin-bang-recovery-machine.md) Recovery machine · [0006](./adr/0006-dong-bo-qua-agent-cap-user-va-mtls.md) Agent và mTLS · [0007](./adr/0007-ky-release-bang-minisign-hai-khoa-ghim.md) minisign hai khóa · [0008](./adr/0008-tuong-thich-phien-ban-bang-khung-header-co-dinh-va-format-floor.md) Format floor · [0009](./adr/0009-giu-lich-su-vinh-vien-archive-thay-cho-xoa.md) Giữ lịch sử vĩnh viễn · [0010](./adr/0010-goi-config-theo-ten-khong-doi-ten.md) Gọi Config theo tên

**Prototype**: [`prototype/tui-layout`](https://github.com/nd2204/kith/tree/prototype/tui-layout/prototypes/tui-layout) (không merge).
