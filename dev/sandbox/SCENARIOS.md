# Kịch bản thử kith với app `shop`

Mỗi kịch bản là một việc một team nhỏ hay gặp, mỗi bước có **Kỳ vọng**. Kết quả khác kỳ vọng là chỗ đáng báo lỗi. Các kịch bản chạy nối tiếp nhau từ trạng thái `demo` để lại; muốn làm lại từ đầu thì `./sandbox.sh reset && ./sandbox.sh up --local && ./sandbox.sh demo`.

```sh
cd dev/sandbox
k() { ./sandbox.sh kith "$@"; }
```

Mở ba tab: alpha http://localhost:8081, bravo http://localhost:8082, charlie http://localhost:8083. Trang tự làm mới mỗi 5 giây; chấm xanh/đỏ cạnh `database`, `payments`, `session` là thứ cần nhìn.

## 1. Đổi mật khẩu database dev

Alice đổi mật khẩu của user `app_dev` (như khi nghi lộ), rồi cập nhật trong kith.

```sh
./sandbox.sh db-password dev dev-db-2
```
**Kỳ vọng:** trong vài giây, tab alpha và bravo báo `database` đỏ, `password authentication failed for user "app_dev"`. Charlie vẫn xanh (user khác, database khác).

```sh
k alpha secrets set DB_PASSWORD dev-db-2 -p shop -c dev
./sandbox.sh app alpha
./sandbox.sh app bravo
k bravo secrets history DB_PASSWORD -p shop -c dev_bob
```
**Kỳ vọng:**
- Cả hai tab xanh lại. Bob không phải chạy lệnh kith nào: Agent đã mang giá trị mới sang bravo, chỉ cần chạy lại app.
- Bravo đọc qua `dev_bob` nhưng `DB_PASSWORD` kế thừa từ `dev`: `history` có 2 lần `set` từ `alpha (alice)`, SOURCE `↳ dev`.

## 2. Branch config: bob ghi đè mà không ảnh hưởng team

```sh
k bravo secrets -p shop -c dev_bob
k alpha secrets set PUBLIC_BANNER "Team dev, sprint 12" -p shop -c dev
./sandbox.sh app alpha; ./sandbox.sh app bravo
```
**Kỳ vọng:**
- Trong `dev_bob`, `PUBLIC_BANNER` có SOURCE `override`, các key khác `↳ dev`; `DATABASE_URL` là `ref`.
- Tab alpha hiện `Team dev, sprint 12`; tab bravo vẫn `Bob's branch`.

```sh
k bravo secrets unset PUBLIC_BANNER -p shop -c dev_bob
./sandbox.sh app bravo
```
**Kỳ vọng:** `unset` trong Branch config chỉ bỏ phần ghi đè: tab bravo hiện `Team dev, sprint 12`, SOURCE thành `↳ dev`. Root `dev` không mất key.

## 3. Key bắt buộc, rollback và SESSION_SECRET

```sh
k alpha secrets unset SESSION_SECRET -p shop -c dev
./sandbox.sh app alpha
```
**Kỳ vọng:** app không chạy: `kith: missing keys required by /srv/shop/kith.yaml: SESSION_SECRET`, nhắc `--allow-missing`.

```sh
k alpha secrets rollback SESSION_SECRET -p shop -c dev --yes
./sandbox.sh app alpha
```
**Kỳ vọng:** rollback ghi một Change mới trả lại giá trị cũ; app chạy lại. Ô `visitor` trên tab alpha giữ nguyên id (cookie vẫn hợp lệ vì secret như cũ).

```sh
k alpha secrets set SESSION_SECRET "$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')" -p shop -c dev
./sandbox.sh app alpha
```
**Kỳ vọng:** tab alpha hiện `visitor <id mới> (new)`: đổi secret ký cookie là đăng xuất mọi người.

## 4. Hai máy cùng sửa một key khi mất mạng

```sh
./sandbox.sh offline alpha; ./sandbox.sh offline bravo
k alpha secrets set PUBLIC_BANNER "Team dev (alice)" -p shop -c dev
k bravo secrets set PUBLIC_BANNER "Team dev (bob)" -p shop -c dev
```
**Kỳ vọng:** cả hai lệnh thành công (ghi offline luôn được), kèm `not synced: the Agent is not running`. Mỗi máy đọc thấy giá trị của mình.

```sh
./sandbox.sh online alpha; ./sandbox.sh online bravo; sleep 8
k alpha conflicts -p shop --reveal
k bravo conflicts -p shop --reveal
./sandbox.sh app alpha
```
**Kỳ vọng:**
- Hai máy liệt kê cùng hai giá trị, và cùng một giá trị đang dùng (`*`).
- `app alpha` vẫn chạy nhưng in cảnh báo Conflict, chỉ lệnh `kith secrets resolve PUBLIC_BANNER -c dev`.

```sh
k alpha secrets resolve PUBLIC_BANNER --pick 2 -p shop -c dev
sleep 2; k bravo conflicts -p shop
```
**Kỳ vọng:** bravo in `No conflicts.` và đọc thấy giá trị được chọn.

## 5. Bob rời team: thu hồi rồi xoay ở nguồn

Trước khi làm, để app trên bravo **đang chạy** (đừng `app bravo` trong lúc này): nó đóng vai laptop bob mang theo, vẫn giữ các giá trị cũ trong bộ nhớ.

```sh
k alpha grants revoke bravo --all -p shop
k alpha secrets -p shop -c dev
k bravo secrets -p shop -c dev
```
**Kỳ vọng:**
- `revoke` nói trước sẽ thu hồi `dev` và `dev_bob`, xoay data key của cả hai, gắn cờ các key bob từng đọc được; hỏi xác nhận.
- Trên alpha, các key của `dev` có cờ `rotate`.
- Bravo báo `no Grant`. Tab bravo vẫn xanh: thu hồi không lấy lại được giá trị bob đã biết, nên phải xoay ở nguồn.

```sh
new="$(./sandbox.sh payments rotate dev)"; echo "$new"
```
**Kỳ vọng:** cả tab alpha lẫn bravo báo `payments` đỏ `401 Unauthorized: invalid API key`.

```sh
k alpha secrets set PAYMENTS_API_KEY "$new" -p shop -c dev
./sandbox.sh app alpha
./sandbox.sh db-password dev dev-db-3
k alpha secrets set DB_PASSWORD dev-db-3 -p shop -c dev
./sandbox.sh app alpha
k alpha secrets -p shop -c dev
```
**Kỳ vọng:**
- Tab alpha xanh lại hết; tab bravo đỏ cả `database` lẫn `payments`: bob không còn dùng được gì.
- Cờ `rotate` mất ở `PAYMENTS_API_KEY` và `DB_PASSWORD`, còn ở các key chưa đặt lại. Key không cần xoay (như `PUBLIC_BANNER`) thì `k alpha secrets unflag PUBLIC_BANNER -p shop -c dev`.
- `./sandbox.sh app bravo` giờ thất bại vì bravo không còn Grant.

## 6. Deploy prod trên charlie

```sh
k charlie secrets -p shop -c dev
k charlie configs list -p shop
k alpha secrets set PUBLIC_BANNER "Production v2" -p shop -c prod
./sandbox.sh app charlie
```
**Kỳ vọng:**
- Charlie không đọc được `dev` (`no Grant`); `configs list` ghi `no grant` cạnh `dev` và `dev_bob`.
- Tab charlie hiện `Production v2`, database `app_prod`, payments `account prod`. Ghi chú của dev không hiện ở đây.

Xuất file cho một bước deploy không chạy được `kith run` (như CI):
```sh
k charlie secrets download -p shop --out /root/shop-prod.env
./sandbox.sh sh charlie     # rồi: ls -l /root/shop-prod.env; cat /root/shop-prod.env; rm /root/shop-prod.env
```
**Kỳ vọng:** file quyền `-rw-------`, `DATABASE_URL` đã được thay `${DB_PASSWORD}` bằng mật khẩu thật.

## 7. Khởi động lại sandbox

```sh
./sandbox.sh down && ./sandbox.sh up --local
k alpha secrets set PUBLIC_BANNER "Production after restart" -p shop -c prod
sleep 3; k charlie secrets get PUBLIC_BANNER -p shop -c prod
```
**Kỳ vọng:** Agent trên cả ba máy tự chạy lại (`./sandbox.sh logs <máy>` có dòng `listening on` mới), đồng bộ tiếp mà không cần `./sandbox.sh agent`. App thì không tự chạy: các tab không mở được cho tới khi `./sandbox.sh app <máy>`.
