# Báo Cáo Kỹ Thuật: Mô-đun Đọc & Xác Thực CCCD/CMND (`internal/cccd`)

> **Dự án:** Hệ thống Đăng ký & Quản lý Thi HSK — Đại học Vinh (`diem-thi-hsk-dhv-backend`)  
> **Phạm vi:** Package `internal/cccd` (tiền xử lý ảnh, AI OCR 2-pass, chuẩn hóa, đối chiếu chéo, worker pool & bảo mật dữ liệu)  
> **Cập nhật:** 2026-11-28

---

## 1. Tổng Quan Chức Năng & Phạm Vi Hỗ Trợ

Mô-đun `internal/cccd` thực hiện trích xuất thông tin văn bản tự động từ ảnh chụp giấy tờ tùy thân Việt Nam để điền sẵn (auto-fill) hồ sơ thí sinh, tuân thủ **Zero-Disk** và **Nghị định 13/2023/NĐ-CP** (không lưu ảnh xuống ổ cứng, không dùng sinh trắc học/nhận diện khuôn mặt, không log PII).

### 1.1. Các loại giấy tờ được hỗ trợ (7 biến thể)
| Mã `type_new` | Nhóm `type` | Loại giấy tờ | Số trường bắt buộc (`cardSpecs`) |
|---|---|---|---|
| `cmnd_09_front` | `old` | CMND 9 số — Mặt trước | 5 (`id`, `name`, `dob`, `home`, `address`) |
| `cmnd_12_front` | `new` | CMND 12 số — Mặt trước | 5 (`id`, `name`, `dob`, `home`, `address`) |
| `cccd_12_front` | `new` | CCCD gắn chip (2014) — Mặt trước | 8 (`id`, `name`, `dob`, `sex`, `nationality`, `home`, `address`, `doe`) |
| `can_cuoc_2023_front` | `new` | Thẻ Căn cước mới (Luật Căn cước 2023, từ 07/2024) — Mặt trước | 5 (`id`, `name`, `dob`, `sex`, `nationality`) |
| `old_back` | `old_back` | CMND 9/12 số — Mặt sau | 4 bắt buộc (`issue_date`, `issue_loc`, `ethnicity`, `religion`) + 1 tùy chọn (`features`) |
| `new_back` | `new_back` | CCCD gắn chip — Mặt sau | 1 bắt buộc (`issue_date`) + 1 tùy chọn (`features`) |
| `can_cuoc_2023_back` | `new_back` | Thẻ Căn cước mới 2024 — Mặt sau | 3 bắt buộc (`address`, `issue_date`, `doe`) + 2 tùy chọn (`home`, `issue_loc`) |

---

## 2. Sơ Đồ Use-Case & Kiến Trúc Hoạt Động

### 2.1. Sơ đồ Use-Case tổng thể

```mermaid
flowchart LR
    User(["Thí sinh / Người dùng đã đăng nhập (JWT)"])
    Admin(["Cán bộ tuyển sinh (Duyệt hồ sơ thủ công)"])

    subgraph CCCD_Module["Mô-đun Đọc CCCD/CMND (internal/cccd)"]
        UC1["UC-01: Tải ảnh lên xử lý nhanh<br/>POST /api/v1/cccd/upload (202 Accepted)"]
        UC2["UC-02: Trích xuất đồng bộ / bất đồng bộ<br/>POST /api/v1/cccd/extract"]
        UC3["UC-03: Tiền xử lý ảnh trong RAM<br/>(EXIF, Hard-Reject, Conditional Enhance, Resize)"]
        UC4["UC-04: Trích xuất AI 2-Pass & Kiểm tra chéo<br/>(Gemini Vision + Luật Căn cước 2023)"]
        UC5["UC-05: Chuẩn hóa địa chỉ 2 phiên bản<br/>(v1 63 tỉnh & v2 34 tỉnh/thành)"]
        UC6["UC-06: Nhận kết quả Real-time qua WebSocket<br/>(hoặc polling GET /api/v1/cccd/jobs/:id)"]
        UC7["UC-07: Tự hủy tác vụ khi ngắt kết nối<br/>(Grace period 3000ms)"]
    end

    User --> UC1
    User --> UC2
    User --> UC6
    UC1 --> UC3
    UC2 --> UC3
    UC3 --> UC4
    UC4 --> UC5
    UC5 --> UC6
    User -. "Đóng tab / rớt mạng" .-> UC7
    Admin -. "Đối chiếu kết quả auto-fill & duyệt" .-> UC6
```

### 2.2. Luồng xử lý chi tiết (End-to-End Pipeline)

```mermaid
sequenceDiagram
    autonumber
    participant Client as Frontend / Client
    participant API as HTTP Handler + RateLimiter
    participant RAM as Preprocess (RAM Only)
    participant Cache as SHA-256 Dedup & Inflight
    participant AI as Gemini Vision API
    participant Eval as Normalizer & Evaluator
    participant WS as WebSocket Hub

    Client->>API: Multipart Upload (≤ 5MB, .jpg/.jpeg/.png)
    API->>API: Check RateLimitByAccountAndIP + Magic Bytes (512B) + DecodeConfig (≤ 40MP)
    API-->>Client: 202 Accepted (< 50ms) + task_id / request_id

    API->>RAM: PrepareImage(rawBytes, cfg)
    RAM->>RAM: 1. AutoOrient (EXIF 0x0112: 1..8)
    RAM->>RAM: 2. Tính brightnessMean & sharpnessVar (Laplacian 3x3)
    alt Ảnh tối đen (<12) / cháy sáng (>250) / mờ tịt (<5)
        RAM-->>WS: Lỗi sớm errorCode=8 (0 token Gemini)
    else Ảnh đạt ngưỡng kiểm tra sơ bộ
        RAM->>RAM: 3. Conditional Enhance (nếu tối/chói/mờ: Denoise + Gamma + CLAHE + Sharpen)
        RAM->>RAM: 4. Resize cạnh dài ≤ 1600px + JPEG Encode (Q90)
        RAM->>Cache: Check SHA-256(image + model + promptHash + 2pass)
        alt Cache Hit (TTL 3 phút)
            Cache-->>WS: Trả kết quả ngay (0 token Gemini)
        else Cache Miss
            Cache->>AI: Pass 1 (gemini-3-flash-preview, timeout 45s, tối đa 2 retry)
            AI-->>Eval: RawExtraction JSON
            Eval->>Eval: Normalizers + Kiểm tra chéo (Điều 21 Luật Căn cước 2023)
            opt Phát hiện mâu thuẫn chéo (SecondPassOnConflict = true)
                Eval->>AI: Pass 2 kèm danh sách conflicts (hints)
                AI-->>Eval: Chọn kết quả có Penalty thấp hơn
            end
            Eval->>WS: Gửi kết quả riêng tới userID (Redis Pub/Sub chỉ mang status, Data: nil)
        end
    end
```

---

## 3. Chi Tiết Các Bước Tiền Xử Lý Ảnh (`image_preprocess.go` & `internal/cccd/preprocess`)

Toàn bộ bước tiền xử lý được viết **100% thuần Go** (`CGO_ENABLED=0`, tương thích static build trong `Dockerfile`), xử lý trực tiếp trên `[]byte` trong RAM:

| Bước | Thành phần / Hàm | Cơ chế kỹ thuật | Thông số mặc định (`DefaultConfig`) | Mục đích |
|---|---|---|---|---|
| **1. Kiểm tra an toàn đầu vào** | `ValidateImageMagicBytes` | Đọc 512 byte đầu (`http.DetectContentType`) + `image.DecodeConfig` | `MaxUploadBytes = 5 MB`, tối đa `40.000.000 px` (40 MP), chỉ nhận `jpeg/png` | Chặn file giả mạo đuôi, file hỏng và decompression bomb |
| **2. Xoay ảnh tự động (EXIF)** | `preprocess.AutoOrient` (`exif.go`) | Đọc segment `APP1` (`Exif\x00\x00`), hỗ trợ `II` (Little-Endian) & `MM` (Big-Endian), tag `0x0112` | `EnableExifOrientation = true` (hỗ trợ đủ 8 hướng `1..8`) | Sửa lỗi ảnh chụp từ điện thoại bị xoay ngang/ngược do `image.Decode` chuẩn bỏ qua EXIF |
| **3. Cắt viền / Nắn góc (Tùy chọn)** | `preprocess.CropAndDeskew` (`geometry.go`) | Downscale `512px` → Gaussian 3x3 → Sobel → Otsu → Dilate → DLT Homography 3x3 / Fallback Deskew (`±12°`) | `EnableCardCropDeskew = false` *(tắt mặc định)* | Tránh cắt nhầm trên ảnh cầm tay/trong ví khi Gemini Vision xử lý tốt ảnh nguyên khung |
| **4. Chặn sớm ảnh hỏng (Tiết kiệm Token)** | `computeQualityMetrics` | Downsample `≤ 800×800`, tính `brightnessMean` (BT.601) và `sharpnessVar` (Laplacian 3x3) | `HardRejectMinBrightness = 12.0`, `HardRejectMaxBrightness = 250.0`, `HardRejectMinSharpness = 5.0` | Trả `errorCode = 8` ngay trước khi gọi Gemini nếu ảnh tối đen, cháy trắng hoặc mờ tịt |
| **5. Tăng cường ảnh có điều kiện** | `preprocess.Enhance` (`enhance.go`) | Chỉ chạy khi `brightnessMean < 95` hoặc `> 185` hoặc `sharpnessVar < 120`: Light Denoise 3x3 → Auto Gamma LUT (`[0.55, 1.65]`) → CLAHE (`8×8` tiles) → Unsharp Mask trên kênh Y | `EnableEnhancement = true`, `CLAHEClipLimit = 2.0`, `SharpenAmount = 0.45` | Làm rõ chữ trên ảnh thiếu sáng/hơi mờ mà không làm biến dạng màu sắc ảnh đã rõ nét |
| **6. Chuẩn hóa kích thước & định dạng** | `resizeBilinear` + `jpeg.Encode` | Thu nhỏ giữ tỷ lệ bằng nội suy song tuyến nếu cạnh dài vượt ngưỡng; chuẩn hóa MIME (`NormalizeImageMimeType`) | `MaxImageEdge = 1600 px`, JPEG Quality `90`, MIME `"image/jpeg"` | Tối ưu băng thông, thời gian suy luận của Gemini Vision và tương thích API |

---

## 4. Độ Chính Xác, Hệ Thống Chấm Điểm & Kiểm Chứng Định Lượng

### 4.1. Lưu ý minh bạch về số liệu độ chính xác (%)
> [!NOTE]
> Trong mã nguồn hiện tại **chưa có bộ benchmark định lượng (Precision / Recall / CER) chạy trên tập ảnh thật có gắn nhãn (ground-truth)**. Các con số phần trăm dưới đây phản ánh **ngưỡng chấm điểm tin cậy (confidence scoring), ngưỡng so khớp địa chỉ và kết quả kiểm thử tự động** đang vận hành thực tế trong hệ thống.

### 4.2. Chỉ số độ tin cậy & Luật đối chiếu chéo (`evaluator.go` & `address_resolver.go`)
1. **Hệ thống chấm điểm tin cậy từng trường (`prob` trong `0.00 – 1.00`)**:
   - **97% (`BaseProb = 0.97`)**: Độ tin cậy cơ sở cho mỗi trường đọc sạch, vượt qua toàn bộ kiểm tra định dạng và đối chiếu chéo.
   - **60% (`UncertainProb = 0.60`)**: Bị hạ xuống 60% và gắn trạng thái `review` nếu AI đánh dấu trường đó nằm trong `uncertain_fields`.
   - **Nhân hệ số 90% (`MediaFactor = 0.90`)**: Toàn bộ trường bị giảm 10% độ tin cậy (còn ~87.3%) và ép `decision = "review"` nếu phát hiện ảnh chụp qua màn hình (`is_screen_photo`), bản photocopy (`is_photocopy`), hoặc mờ/lóa (`is_blurry_or_glare`).
   - **85% (`ProvinceOK = 0.85`) / 70% (`ProvinceWeak = 0.70`)**: Điểm đánh giá độ khớp mã tỉnh (3 chữ số đầu của CCCD 12 số) với quê quán/nơi thường trú.
2. **Đối chiếu chéo logic theo Điều 21 Luật Căn cước 2023**:
   - Kiểm tra độ dài mã định danh (`9` hoặc `12` chữ số) và tính nhất quán của: **3 chữ số đầu** (63 mã tỉnh/thành hợp lệ trong `vn_geo.go`) ↔ **chữ số thứ 4** (thế kỷ sinh + giới tính `0..9`) ↔ **2 chữ số tiếp theo** (năm sinh) ↔ **mốc hết hạn** (`14 / 25 / 40 / 60` tuổi).
   - Khi phát hiện mâu thuẫn (ví dụ số CCCD mâu thuẫn giới tính hoặc năm sinh), hệ thống tự động kích hoạt **Pass 2** (`SecondPassOnConflict = true`) kèm gợi ý sửa lỗi và chọn kết quả có tổng điểm phạt (`Penalty`) thấp hơn.
   - Tuyệt đối **không suy diễn dữ liệu** (`H-04`): Không tự đoán giới tính từ số CCCD khi ảnh không đọc được; tự động loại bỏ giá trị `StatusInvalid` để không làm hỏng các trường hợp lệ khác.
3. **Độ chính xác phân giải địa chỉ hành chính (`internal/location/matcher`)**:
   - Ngưỡng fuzzy matching Levenshtein tối thiểu: **≥ 85% (`0.85`)**.
   - Hàm chấm điểm bảo toàn dấu tiếng Việt: `CombinedAddressScore = 0.65 × normalized + 0.35 × diacritic`.
   - **Ambiguity Gate (`Δ < 0.05` — chênh lệch < 5%)**: Nếu ≥ 2 xã/phường cùng đạt ngưỡng nhưng chênh lệch điểm dưới 5% (ví dụ `"Xã Bảo Thanh"` vs `"Xã Bảo Thạnh"`), hệ thống **không tự chọn**, chuyển sang `address_resolution_status = "requires_confirmation"` kèm danh sách gợi ý để người dùng xác nhận.

### 4.3. Con số năng lực vận hành & Kết quả kiểm thử thực tế
| Hạng mục | Con số / Chỉ số đo được | Nguồn xác thực trong dự án |
|---|---|---|
| **Tốc độ tiếp nhận Fast-Path (`/cccd/upload`)** | **< 50 ms** (trả `202 Accepted` ngay trong RAM) | `internal/cccd/handlers/cccd_upload.go`, `TestUpload_FastPath_Returns202Under50ms` |
| **Độ chịu tải đồng thời & Hàng đợi** | WorkerPool **512 slots**, JobQueue **128 slots**, mặc định **4** concurrent workers (`CCCD_MAX_CONCURRENCY`), Rate Limit **2 RPS / burst 5** kép theo Account + IP | `internal/cccd/worker/ocr_engine.go`, `internal/cccd/service.go`, `internal/cccd/route.go` |
| **Thời gian chờ AI & Chống treo** | **45 giây/lần** gọi Gemini (`GEMINI_TIMEOUT_S`), tối đa **2 lần retry**, tổng timeout job `max(60, 2×45 + 20) = 110 giây`; hủy ngay nếu WS ngắt quá **3.000 ms** | `internal/cccd/config.go`, `internal/cccd/service.go`, `API_DOCUMENTATION.md` |
| **Bảo mật & Tuân thủ TTL dữ liệu** | **0 byte** ghi ra đĩa (Zero-Disk), **0 PII** trên Redis Pub/Sub, TTL RAM tối đa **3 phút (180s)**, Single-Read Auto-Purge, janitor **60 giây** | `internal/cccd/service.go`, `internal/cccd/worker/ocr_engine.go` |
| **Kết quả Unit & Pipeline Tests** | **100% PASS** trên toàn bộ 4 sub-packages (`handlers`, `preprocess`, `tests`, `worker`) | `go test -v ./internal/cccd/...` |
| **Kết quả Race & Stress Test (v1.2.12)** | **100% PASS** trên 8 packages (`go test -race -count=1`, 31.56s, **0 data race**); **50 vòng lặp** stress test (`~2.250` lượt chạy, 34.47s) | `API_DOCUMENTATION.md` (Changelog v1.2.12) |
| **Khả năng đóng gói & Triển khai** | Static binary thuần Go (**`CGO_ENABLED=0`**), không phụ thuộc thư viện C++/OpenCV | `Dockerfile`, `CGO_ENABLED=0 go build ./cmd/api` |

---

## 5. Khuyến Nghị Cải Tiến Tiếp Theo (Nếu Cần Mở Rộng)
1. **Xây dựng bộ Benchmark Ground-Truth**: Thu thập ~100–200 ảnh CCCD/CMND mẫu (đã che/ẩn danh hoặc dữ liệu tổng hợp) kèm nhãn chuẩn để đo thực nghiệm chỉ số **Exact Match Rate (%)** theo từng trường (`id`, `name`, `dob`, `address`) và **Latency p50/p95**.
2. **Tinh chỉnh ngưỡng `HardReject*` theo dữ liệu thực tế**: Theo dõi log `error_code = 8` trên môi trường staging để tinh chỉnh `HardRejectMinSharpness` (hiện là `5.0`) và `HardRejectMinBrightness` (`12.0`) nhằm tối ưu tỷ lệ tiết kiệm token mà không chặn nhầm ảnh hợp lệ.
