# Gọi Config theo tên, không đổi tên; tạo trùng tên đồng thời thì giữ cả hai

Mọi chỗ trỏ tới một Config đều gọi nó bằng tên: `config` trong `kith.yaml`, tham chiếu `${project.config.KEY}`, cờ `-c`, biến `KITH_CONFIG`, và cả Active config lưu trên máy. Tên Project, Environment và Config không đổi được trong v1. Lý do là những chỗ đó nằm rải rác ở file commit trong repo, trong Config của Project khác và trên những máy đang offline, nên đổi tên sẽ làm chúng gãy âm thầm. Không có server để báo cho mọi nơi cùng lúc. Muốn đổi tên thì tạo Config mới, chuyển key bằng `secrets download | secrets upload`, rồi archive Config cũ ([ADR 0009](./0009-giu-lich-su-vinh-vien-archive-thay-cho-xoa.md)). Bên dưới, mỗi Config vẫn có id riêng nằm trong header Change ([ADR 0003](./0003-log-change-co-chu-ky-dang-dag.md)). Tên chỉ là thứ con người và file Setup dùng.

Hai Admin tạo cùng một tên lúc offline sẽ sinh ra hai Change đồng thời trong log Project, tức hai Config có id khác nhau. kith **giữ cả hai**. Tên thuộc về Config thắng theo quy tắc tất định của gộp: HLC lớn hơn thắng, hòa thì so public key Machine. Config thua hiện dưới tên `<tên>#<short hash của Change tạo nó>`, TUI và `kith doctor` cảnh báo, và Admin xử lý bằng cách archive nó.

## Considered Options

- **Gọi theo id, tên chỉ là nhãn đổi được**: bị loại. `kith.yaml` và tham chiếu sẽ phải chứa id khó đọc, hoặc phải có thêm một bước phân giải từ tên sang id, và bước đó gặp lại đúng vấn đề tên trùng.
- **Cho đổi tên, chỗ cũ trỏ theo tên cũ thì báo lỗi**: bị loại. Máy offline và các nhánh git cũ vẫn mang tên cũ, nên lỗi xuất hiện rải rác rất lâu sau khi đổi. Giữ alias tên cũ thì lại cần luật gộp cho alias.
- **Active config lưu id, phần còn lại theo tên**: bị loại. Sau khi trùng tên, máy tạo Config thua sẽ âm thầm dùng một Config khác với cái mà `kith.yaml` và tham chiếu đang trỏ tới.
- **Gộp hai Config trùng tên làm một**: bị loại. Hai Change tạo đồng thời không cho biết cái nào đúng, còn gộp tự động thì có thể trộn secret của hai Config lại với nhau.

## Consequences

- Khi tên chuyển sang một Config khác vì Config của máy mình thua, máy đó dùng Config thắng ngay từ lần `run` sau, và `run` in cảnh báo ra stderr. Việc đổi sang Config khác không bao giờ diễn ra âm thầm.
- Change đã ghi vào Config thua vẫn còn trong log của nó và đọc được qua tên có hậu tố `#`. Cần thì chuyển key sang Config thắng bằng tay trước khi archive.
- Tên không được chứa `.` (vì tham chiếu dùng dấu chấm) hay `#` (vì là hậu tố của Config thua). Slug Project và Environment theo mẫu `[a-z0-9][a-z0-9-]*`. Branch config theo mẫu `<env>_[a-z0-9][a-z0-9_-]*`, nên dấu `_` đầu tiên luôn tách tên root khỏi phần branch.
- Slug Project chỉ duy nhất theo những gì một máy biết. Máy đã biết một Project trùng slug thì `projects create` và `join` đều từ chối.
