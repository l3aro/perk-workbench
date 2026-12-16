# Tern native parity plan

## Mục tiêu và nguyên tắc

Perk Workbench trên Tern có chức năng và quy tắc an toàn tương ứng với TUI hiện tại; hai giao diện dùng chung state, workflow, database services và cấu hình. TSP chỉ là lớp trình bày và input. Terminal không hỗ trợ TSP tiếp tục dùng TUI. Chỉ một runtime sở hữu TTY tại một thời điểm.

Tern dùng dispatcher gửi request vào model chính; snapshot chỉ phục vụ hiển thị và không thay thế model. Giữ TUI hoạt động trong suốt quá trình; chỉ coi là parity khi action chạy native đầy đủ, không tính fallback.

## Quyết định phạm vi (2026-12-15)

Các mục dưới đây là phạm vi đã chốt cho từng khu vực:

- **DDL native: parity đầy đủ.** Create/rename/delete database và schema, sửa column, create/edit/delete foreign key, edit index (kể cả unique/type theo driver), bên cạnh table/add-drop column/create-drop index. Giữ confirm cho thao tác phá hủy và kiểm tra khả năng driver như TUI.
- **Browse row limit:** limit chỉnh được trong filter panel, truyền qua `BrowseOptions.Limit`; bỏ hằng số 100 cố định. Giữ paging và sort khi đổi limit.
- **Completion:** popup danh sách do app vẽ, mở bằng Ctrl+Space, điều hướng j/k/↑/↓, Enter/Tab chấp nhận, Esc đóng. Không dựa vào selection của Tern; chèn theo caret hiện tại. Giữ ghost inline làm preview.
- **Chat:** render Markdown, apply SQL vào editor (Ctrl+A), slash commands (`/new`, `/history`, `/yolo on|off`, `/share on|off`), clear/delete conversation (Ctrl+L/Ctrl+D) và provider/AI setup wizard. Giữ approval và prompt history hiện có.
- **Palette:** sinh từ toàn bộ command registry như CLI, kèm availability theo state/focus; bỏ shortlist. CLI đổi mặc định `app.palette` sang Ctrl+K để khớp TSP.
- **Results grid:** scroll liên tục cả dòng và cột, selection reveal như TUI; bỏ phân trang 18×3. Giữ giới hạn 500 dòng/300 rune mỗi ô.
- **Settings:** giữ Tern-owned: theme/appearance thuộc Tern; không map `config.json` keybindings và không persist toggle vim native. Native vẫn nhận `VimMode` từ snapshot và toggle bằng badge.
- **Tiện ích TUI port:** phím yank/copy `y` cho cell và query log; focus pane 1/2/3/4; fullscreen pane `f`. Không làm context menu `,` (native dùng nút trên toolbar/modal).
- **Release gate:** kiểm chứng ghi native trên SQLite, MySQL, PostgreSQL và MongoDB document write (insert/replace/delete), kèm read-only, `--pin`, cancel, reconnect, Unicode và dữ liệu dài.

## Đã triển khai

- **Runtime/state:** dispatcher có kiểu, routing async qua model chính, session/connection/request ID, revision snapshot, query cancel giữ kết quả trước, chờ các lượt đọc kết thúc trước khi đóng service. Khi có TSP lúc khởi động, tiến trình chạy native-only (headless state engine, Tern sở hữu TTY); không có TSP thì TUI chạy như cũ (`TERN_TSP=0`, terminal thường, screen/zellij hoặc tmux không có Tern). Esc chỉ đóng dialog; Ctrl+Q mở dialog Disconnect (D) / Quit (Q) / Cancel (C).
- **Grid và results/browse:** grid `el.Table` chọn từng ô bằng bàn phím/chuột, `aria-selected`, cuộn cửa sổ liên tục 18 dòng × 6 cột bám selection, chi tiết giá trị gốc + copy, Home/End/Ctrl+Home/End, phân trang dữ liệu Browse bằng nút hoặc Ctrl+PageUp/Down. Giữ 500 dòng/300 rune mỗi ô. Query Log là bảng ghim dưới cùng bên phải.
- **Shell, schema và DDL:** bố cục pane giống TUI, focus pane 1/2/3/4, fullscreen `f`, palette theo action khả dụng, help/settings overlay, confirmations là modal overlay. Sidebar schema có filter fuzzy/glob dùng chung, thu gọn/mở rộng, cây object, tabs `SQL | Browse | Columns | Indexes | Foreign Keys`, `SQL | Diagram`. Assistant là pane bên phải mặc định khi AI bật (Ctrl+G ẩn/hiện, `4` focus, nút expand hoặc `f` khi focus controls để fullscreen riêng). Structure dùng `ui.Table`. Diagram có quan hệ đi vào/đi ra, cardinality `1 : 1`/`1 : N` suy luận từ unique/primary-key index của bảng con, tải async và retry. DDL native đầy đủ: create/rename/drop table/database/schema, add/alter/drop column, create/replace/drop index, create/edit/drop foreign key; read-only ẩn/chặn thao tác; tự tải lại section liên quan.
- **Browse:** đọc table/view/collection async có cancel, filter nhiều cột (LIKE/pattern/so sánh/NULL), sort xoay vòng, paging, đổi limit 25/50/100/250, cell viewer/copy. Ghi row native: insert (DEFAULT/NULL/VALUE), edit cell, delete row với identity có kiểu, confirm, kiểm tra read-only và `RowsAffected == 1`, reload trang hiện tại. Có document editor native cho MongoDB (insert/replace/delete document), Delete document qua nút/palette/phím `d`, confirm và ghi Query Log; test tầng view/controller đầy đủ.
- **Query, editor và log:** editor multiline, Unicode/IME preedit/commit, selection + thay/xóa vùng chọn, undo/redo, history Ctrl+P/N, Ctrl+Left/Right theo từ Unicode, Ctrl+Home/End, Home/End theo dòng, validation, external editor (Ctrl+E), completion popup Ctrl+Space + ghost inline, Explain, Query Log chi tiết/paging/replay. Vim insert mode dùng node editor riêng không có `mode` label để Tern giữ native editing (selection/IME), còn normal mode vẫn tắt native editing. Đã sửa precedence của shortcut `m`/`r` từng nuốt chữ `m` khi gõ trong editor.
- **Connections, plugins và settings:** màn hình connection native (profile, TLS, file picker SQLite, test/connect, credential che, confirm remote không TLS); `--pin` và read-only giữ qua chuyển connection. Plugin manager dùng loader/config thật: status live, refresh, inspect/hash preview, enable, remove, restart và confirm gắn action/target; approve băm file trước/sau inspect. Settings overlay chỉ hiển thị session facts; theme/keybindings thuộc Tern. VimMode nhận từ snapshot, toggle bằng badge.
- **AI, notification và tiện ích:** notification popup + sheet history/detail, không phá draft/detail đang xem. Chat native dùng workflow chính cho gửi, streaming, history, hủy, approval; pane docked bên phải mặc định với header compact, nút expand/fullscreen và exit; thread dùng Tern `message`/`md` (GFM, code highlight), empty state có `suggestions` (rows ở dock, cards khi fullscreen), tool activity/`spinner`/lỗi dùng `tool`; slash command menu dạng `list` nổi trên composer (gõ `/` để mở, filter, Up/Down/Ctrl+K/J, Tab/Enter, click, Escape), completion hai cấp cho command có tham số ở cả native và TUI (`/yolo` → `/yolo on|off`, `/share` → `/share on|off`), `/new`, `/history`; Apply SQL Ctrl+A; Clear/Delete Ctrl+L/Ctrl+D. AI settings CRUD 3 lớp ở cả native Tern và TUI wizard: providers (endpoint + API driver + auth token), models thuộc provider kèm API driver override (`model_api`), roles `assistant`/`oracle`/`spark` (provider + model + system prompt); form native hỗ trợ focus/caret, masked secret, select provider/model và confirm khi xóa; lưu user AI config rồi reload client. Phím `r` reset sort/filter, `s` sort cột đang chọn.
- **Kiểm chứng đã chạy:** test race cho query/cancel/session cũ; Tern headless cho SQLite (query, Browse, ghi row, DDL add column, Explain, lọc/sort, notifications, chat một lượt, plugin manager); PostgreSQL 18 cô lập cho thu gọn schema và test tích hợp FK composite/constraint trùng tên; MongoDB 8 cô lập cho filter, sort, kết quả rỗng không metadata, document write; MySQL live service test cho add/alter/drop column, index replace/drop, FK create/drop; `TERN_TSP=0` mở TUI thường và chạy `select 42`; test race cho chat/ternview và kiểm tra live trên Tern cho slash command menu cùng `/yolo on|off` và `/share on|off`; PTY smoke `TestBuiltHostSQLitePTYReachesReady` exit sạch sau Ctrl+C (đã sửa lỗi auto-probe Tern lần hai trong TUI nuốt phím trong giây đầu).

## Còn lại

- [ ] **Kiểm chứng driver native UI.** Đã kiểm tra live native Tern: MySQL 8.4 (`office`, 8 bảng): query + insert/delete row + add-column DDL; PostgreSQL 18 (`employees`): query + insert/delete row + add-column DDL; MongoDB 8 (`atlas`, 7 collection): query + insert/replace/delete document. Sửa lỗi wrapper plugin che mất `RowWriter`/`DocumentWriter` khi plugin có custom workspace view (MongoDB từng không hiện nút document), thêm Delete document native kèm test, và route native document write qua model để ghi Query Log/status. Còn reconnect sau plugin restart.
- [ ] **Chat end-to-end.** Kiểm thử live tool read/write + approval, streaming/tool activity; AI settings CRUD 3 lớp (provider/model/role, masked secret, delete guards) mới có unit tests, chưa click-through đầy đủ trên Tern thật.
- [ ] **Notification trên thiết bị thực.** Đã kiểm tra live trên Tern: bell đếm entry, mở sheet history, chọn entry, detail read-only + Copy, đóng bằng Escape sau nhiều query. Còn quan sát popup toast đầy đủ trên UI thật (ctl chờ animation làm toast hết TTL) và kiểm tra persistence sau restart; ghi nhận chat native đã kiểm tra thủ công: dock phải mặc định, empty state, suggestion, gửi/nhận, message/table, fullscreen, Ctrl+G, slash command menu + `/yolo on|off`, `/share on|off` completion/execution và chuyển conversation.
- [ ] **IME và selection.** Kiểm tra trên Tern 0.9.56 với native editing: selection (`Meta+a` trong scenario) + `type` hoặc `commit` trực tiếp thay vùng chọn đúng qua `edit` event; nhưng `preedit` rồi `commit` lại gửi key (`shift+p`) thay vì `edit` nên chèn ở caret — hành vi phía Tern host, app không nhận được selection range để tự thay. Lệnh scenario `select-text` không tạo selection trên field Tern (`textarea.tv-input` rỗng). Vim insert mode đã sửa dùng node `editor-insert` không `mode` để giữ native editing; còn kiểm thử IME thật trên thiết bị.
- [x] **Phím/tổ hợp trên Tern thật.** Đã xác minh live: Ctrl+Enter chạy query, Ctrl+P/N recall history, Ctrl+Z/Ctrl+Y undo/redo; bổ sung xử lý Ctrl+Home/End cho editor và schema/browse filter (trước đó thiếu nên cursor không về đầu/cuối). Lưu ý scenario Tern trên Linux dùng `Meta+...` để gửi Control cho app.
- [ ] **Hiệu năng và accessibility.** Đo lại render grid trên Tern thật với cửa sổ cuộn mới; kiểm thử screen reader thật (mới soi accessibility tree).
- [ ] **Parity matrix và release gate.** Lập ma trận action từ command registry/feature packages (native, keyboard, pointer, driver, test), không chỉ đếm màn hình. Kiểm thử SQLite/MySQL/PostgreSQL/MongoDB, plugin failure, reconnect, read-only, `--pin`, cancel, confirmation, Unicode, dữ liệu dài, Tern dark/light, resize, accessibility, TTY cleanup, `TERN_TSP=0` và terminal thường.

## Giới hạn nền tảng / không làm

- **Scroll API:** `Surface.Scroll`/`Reveal` thuộc host surface, viewer không truy cập được; dùng cửa sổ cuộn thay vì render 500 hàng. `Resize` không báo chiều cao viewport.
- **Yank `y`:** SDK chỉ copy qua field button (`Act: "copy"`), không có clipboard programmatic; cell/query log copy bằng nút Copy trong detail.
- **Context menu `,`:** không port theo quyết định; native dùng nút trên toolbar/modal.
- **Settings native:** theme/appearance/keybindings thuộc Tern, không map `config.json`; native chỉ hiển thị session facts và nhận `VimMode` từ snapshot.

## Thứ tự ưu tiên

1. Kiểm chứng driver native UI + release-gate matrix (rủi ro lớn nhất còn lại).
2. Kiểm thử chat/notification end-to-end và hoàn thiện chat nâng cao.
3. Sửa/kiểm thử IME selection và xác minh phím tắt trên Tern thật.
4. Đo hiệu năng grid và kiểm thử screen reader.
