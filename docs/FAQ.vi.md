# FAQ & các lỗi thường gặp

**Bắt đầu từ đây:** chạy `agy-byom doctor`. Lệnh này kiểm tra gateway, trạng thái đồng bộ với Antigravity và từng provider ngay lúc đó, thường chỉ ra nguyên nhân trước khi bạn đọc phần bên dưới. Cần các bước cài đặt? Xem [Bắt đầu nhanh](../README.vi.md#bắt-đầu-nhanh).

Ghi chú riêng từng hệ điều hành: [TROUBLESHOOTING_MACOS.md](TROUBLESHOOTING_MACOS.md) và [CROSS_PLATFORM.md](CROSS_PLATFORM.md) (viết bằng tiếng Anh).

## Model không hiện trong danh sách

Đây là lỗi hay gặp nhất. Chọn trường hợp khớp với nơi bạn đang nhìn.

### Trong Antigravity App hoặc IDE

0. Chạy `agy-byom fix` để tự sửa những gì an toàn để sửa, rồi `agy-byom verify` (cả hai cần agy-byom v1.5.7 trở lên; riêng `verify` có từ v1.5.6). Với App và IDE, lệnh cho biết `language_server` đang chạy có nhận URL gateway không (Linux), nó có hỏi gateway danh sách model không, Google có trả lời không và đã thêm bao nhiêu mục BYOM; với CLI thì hỏi thẳng `agy models`. Lệnh in ra cách sửa có khả năng nhất. Mỗi bề mặt nhận đúng một kết luận — `PASS`, `WARNING`, `FAIL`, `SKIPPED` hoặc `UNKNOWN` — và chỉ khi kết luận `FAIL` đã được xác nhận thì lệnh mới thoát với mã khác 0; bước kiểm tra không đủ bằng chứng được báo là `UNKNOWN` chứ không phải là đạt.
1. Chạy `agy-byom doctor` và đọc các dòng `[Antigravity ...]`. `pending=0` và `inSync=true` nghĩa là settings đã áp dụng. Nếu `pending` lớn hơn 0, chạy `agy-byom sync-antigravity`. Khi gateway đang chạy, doctor còn hiện file config mà CLI đọc (`[Config Vault]`) bên cạnh file mà gateway báo (`[Gateway Vault]`); khi chúng khác nhau, doctor sẽ cảnh báo, vì gateway lúc đó phục vụ một danh sách model khác. Trên Linux, hãy chạy lại `agy-byom install` để unit systemd trỏ về cùng thư mục.
2. Kiểm tra model đã bật và không bị ẩn: `agy-byom settings` liệt kê các model ẩn, `agy-byom settings --unhide <provider>/<model>` cho hiện lại. Model ẩn vẫn route được nhưng không bao giờ xuất hiện trong danh sách chọn.
3. Thoát hẳn Antigravity rồi mở lại. Reload cửa sổ là chưa đủ, vì shell hook chỉ được đọc khi ứng dụng khởi động.
4. Mở Antigravity từ launcher trên desktop hoặc từ terminal mới mở sau khi cài. Người dùng macOS xem [TROUBLESHOOTING_MACOS.md, mục 4](TROUBLESHOOTING_MACOS.md#4-antigravity-ide-29-requests-are-not-routed-stale-shell-hook).
5. Dùng Visual Studio Code thường với extension Antigravity? Mặc định tính năng này tắt: xem [Tùy chọn hỗ trợ extension Antigravity trên VS Code](../README.vi.md#tùy-chọn-hỗ-trợ-extension-antigravity-trên-vs-code).

### Trong CLI `agy` (`/model` hoặc `agy models` không có mục `byom/...`)

CLI dựng danh sách model từ địa chỉ gateway trong biến môi trường, mà chỉ Antigravity App/IDE mới được nhận biến này tự động. Có hai cách:

- khởi động CLI bằng `agy-byom agy` (cần agy-byom v1.5.5 trở lên), hoặc
- khai báo các biến sau trong profile của shell để lệnh `agy` trơn dùng được:

```bash
export CLOUD_CODE_URL="http://127.0.0.1:24180"
export GOOGLE_GEMINI_BASE_URL="http://127.0.0.1:24180"
export AICODE_ENDPOINT_URL="http://127.0.0.1:24180"
```

Với `agy` 1.5.30 trở lên, bạn còn cần agy-byom v1.5.4 trở lên vì bản này mới ghi settings theo định dạng mới. Sau khi nâng cấp, chạy `agy-byom sync-antigravity`.

### `api key is required for Google AI backend`

Được báo trong [#62](https://github.com/minhdevtry/agy-byom/issues/62) khi dùng Orchestrator gốc cùng Executor BYOM trên CLI trơn. Đây là bước kiểm tra nằm trong chính `agy`, còn gateway không xác thực key. Người báo lỗi đã xử lý bằng cách khai báo một giá trị giả bất kỳ, không rỗng:

```bash
export GOOGLE_API_KEY="agy-byom-local"
```

Báo cáo đó cũng cảnh báo đừng dùng `GEMINI_API_KEY` cho trường hợp này, vì theo họ nó chuyển CLI sang chế độ API key và làm mất dòng Orchestrator gốc. Phần này chúng tôi chưa tự tái hiện được.

### Thiếu một model ChatGPT (ví dụ GPT-6.3 Astra)

agy-byom chỉ liệt kê những gì ChatGPT báo là tài khoản của bạn dùng được. Chạy `agy-byom chatgpt models`: nếu model có trong danh sách, thêm bằng `agy-byom chatgpt models --add --sync` rồi khởi động lại Antigravity; nếu không có, tài khoản hoặc gói của bạn chưa được dùng model đó (có nhiều tài khoản thì thử `--account <id>`). Xem [#63](https://github.com/minhdevtry/agy-byom/issues/63).

### Model biến mất sau `/fork` trong CLI `agy`

Đang theo dõi ở [#52](https://github.com/minhdevtry/agy-byom/issues/52). Cuộc hội thoại sau khi fork gửi request thẳng tới Google mà không đi qua gateway, nên agy-byom không hề thấy; có vẻ đây là logic fork của chính `agy`. Cách tạm: chọn lại model BYOM trong cuộc hội thoại đã fork.

## Làm sao để thêm gateway dùng API key khi đã đăng nhập ChatGPT?

Chọn ID provider chưa dùng. Nếu dùng lại ID, lệnh sẽ cập nhật provider hiện có. Đặt biến môi trường `TEAM_GATEWAY_KEY` bằng key do gateway cấp, rồi thay URL và ID model trong ví dụ bên dưới. Giữ riêng phiên đăng nhập ChatGPT. Không sao chép token OAuth hay header của provider khác vào cấu hình này.

```bash
agy-byom add-provider --id team-gateway --base-url https://gateway.example/team/v1 \
  --api openai-compatible --auth bearer --api-key-env TEAM_GATEWAY_KEY \
  --model example-model
```

Chọn cặp tham số phù hợp với giao thức của gateway. Với URL cơ sở trên, nút **Test** trong BYOM Studio gửi yêu cầu POST đến đường dẫn tương ứng.

| `--api` | `--auth` | Đường dẫn |
| --- | --- | --- |
| `openai-compatible` | `bearer` | `/team/v1/chat/completions` |
| `openai-responses` | `bearer` | `/team/v1/responses` |
| `anthropic-messages` | `apiKey` | `/team/v1/messages` |

Nếu gặp lỗi 404, hãy kiểm tra đường dẫn cơ sở và giao thức. Với lỗi 401, kiểm tra key của gateway và kiểu xác thực. `--api-key-env` giúp tránh để lộ key trên dòng lệnh, nhưng CLI vẫn [lưu key trên máy](../PRIVACY.md).

## Request bị lỗi

### HTTP 400 nhắc tới tool call, tool ID hoặc thought signature

Thường là provider đang đặt sai dialect API (`openai-compatible`, `openai-responses` hoặc `anthropic-messages`), hoặc provider khắt khe về định dạng tool call. Chạy `agy-byom test-tools --provider <id> --model <model>` để kiểm tra function calling. Gateway cố ý dừng sau hai lần bị từ chối do chính request (không thử hết danh sách fallback) theo [ADR 0003](adr/0003-payload-error-fallback-cap.md), nên lỗi 400 trả về nhanh thay vì sau một chuỗi thử lại dài.

### 401 hoặc 403 từ provider

Key sai, hết hạn hoặc không có quyền với model đó. `agy-byom doctor` thử trực tiếp từng model và chỉ ra model nào lỗi. Nên thêm provider bằng `--api-key-env <TÊN_BIẾN>` để key không nằm trong lịch sử shell.

### Fallback không chạy khi gặp 402, 403 hoặc 404

Mặc định gateway chỉ chuyển sang model dự phòng khi lỗi mạng, `5xx`, `408`, `429` và tràn context. Thêm mã khác bằng `agy-byom settings --fallback-on-statuses 402,403` (nhận mã cụ thể, `4xx`, `5xx` hoặc `any`; các lỗi nhóm 400 do chính request vẫn bị giới hạn như đã nêu ở trên).

### Giữ fallback trong một nhóm key hoặc model (fallback pool)

Mặc định mọi model dùng chung `routing.fallbackOrder`, sau đó đến các model còn lại đang bật. Để tách riêng một nhóm, thêm nó vào `routing.fallbackPools` trong `config.json` hoặc tại **BYOM Studio → More → Routing → Fallback pools**:

```json
"fallbackPools": {
  "carbon": { "models": ["paid-1/gemini-4-carbon", "paid-2/gemini-4-carbon"] }
}
```

- Fallback chỉ hoạt động khi `routing.fallbackEnabled` đang bật.
- Ghi mỗi mục dạng `provider/model-id`. ID model trần và alias bị bỏ qua, và `agy-byom doctor` sẽ báo.
- Mỗi model chỉ thuộc một pool.
- Pool được cô lập trừ khi đặt `"isolated": false`: khi model chính của request nằm trong pool, chỉ các thành viên của pool được thử. Với `false`, thành viên pool được thử trước, sau đó đến thứ tự chung.
- Cô lập chỉ áp dụng cho fallback. Các luật định tuyến (tier, subagent, chuyển hướng đa phương tiện) vẫn chọn model chính, và model đó quyết định pool nào được dùng.

### Tôi đang đứng sau proxy của công ty

Đặt `agy-byom settings --proxy-url http://proxy.example.net:8080`. Đích loopback luôn kết nối trực tiếp, `NO_PROXY` được tôn trọng, và `HTTP_PROXY`/`HTTPS_PROXY` áp dụng khi chưa đặt URL. Chi tiết: [Proxy cho kết nối ra ngoài](../README.vi.md#proxy-cho-kết-nối-ra-ngoài-tùy-chọn).

## Cài đặt, cập nhật và gỡ bỏ

### Quay lại phiên bản cũ sau khi đã thêm provider `gemini-native`

Bản 1.5.13 trở về trước không biết dialect `gemini-native` và từ chối toàn bộ cấu hình, nên không provider nào được nạp. Trước khi hạ cấp, hãy sao lưu rồi sửa `config.json` (`~/.config/agy-byom/` trên Linux, `~/Library/Application Support/agy-byom/` trên macOS, `%AppData%\agy-byom\` trên Windows). Với mỗi provider `gemini-native`, hãy xóa nó, hoặc nếu là Google AI Studio thì đặt:

```json
"api": "openai-compatible",
"auth": "bearer",
"baseUrl": "https://generativelanguage.googleapis.com/v1beta/openai"
```

Nếu đã hạ cấp rồi, sửa như trên và khởi động lại gateway.

### `agy-byom: command not found`

Thêm `~/.local/bin` vào `PATH`. Trên macOS: [TROUBLESHOOTING_MACOS.md, mục 2](TROUBLESHOOTING_MACOS.md#2-agy-byom-command-not-found-after-installing).

### Trình cài đặt Windows lỗi khi đọc `SHA256SUMS`

Đã sửa từ v1.5.3 ([#34](https://github.com/minhdevtry/agy-byom/issues/34)). Chạy lại `npx.cmd -y agy-byom@latest install` hoặc lệnh dự phòng `get.cmd` trong [README](../README.vi.md#cài-đặt--cập-nhật) để lấy trình cài mới nhất (trình cài `.ps1` đã được thay bằng `get.cmd` / `install.cmd`).

### `agy-byom check-update` báo 403 hoặc "update check failed"

GitHub giới hạn số lần gọi API ẩn danh theo từng địa chỉ IP. Lỗi này vô hại và tự hết sau một lúc. Đặt `AGY_BYOM_NO_UPDATE_CHECK=1` để tắt hẳn việc kiểm tra.

### agy-byom có thay đổi bản cài Antigravity của tôi không? Gỡ thế nào?

Nó không bao giờ patch file của Antigravity. Nó chỉ ghi mục model vào các file `settings.json` của Antigravity, một shell hook và một thư mục plugin. `agy-byom uninstall` hoàn tác tất cả, còn `agy-byom uninstall --purge` xóa thêm vault, dữ liệu telemetry và plugin. Lệnh báo cáo đúng những gì đã xảy ra: nếu không dừng được service, hoặc không dọn được settings của Antigravity, lệnh thất bại và không xóa gì nhạy cảm; và nếu settings của IDE vẫn còn giá trị do bạn tự đặt, uninstall sẽ nói rõ nó còn lại gì thay vì báo đã gỡ sạch. `--purge` chỉ xóa thư mục `.../agy-byom` dạng tuyệt đối, đã sạch, không có symlink nào trong đường dẫn, và kiểm tra cả hai mục tiêu trước khi xóa bất cứ thứ gì. Vị trí file mặc định theo từng hệ điều hành có trong [CROSS_PLATFORM.md](CROSS_PLATFORM.md).

## Vẫn chưa được?

Chạy `agy-byom doctor --json` rồi làm theo [BUG_REPORTING.md](BUG_REPORTING.md): tài liệu này nêu cần đính kèm gì và cách che thông tin bí mật trước khi mở issue.
