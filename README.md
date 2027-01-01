# Reservasi Kursi

REST API reservasi kursi event dengan Go dan PostgreSQL. Jika banyak orang memilih
kursi yang sama secara bersamaan, hanya satu yang berhasil.

## Alur

1. Pengunjung menahan kursi selama 10 menit.
2. Konfirmasi menerbitkan tiket dengan kode unik.
3. Kursi yang tidak dikonfirmasi kembali tersedia.
4. Penyelenggara melakukan check-in; satu tiket hanya berlaku sekali.

## Menjalankan

Dengan Docker:

```sh
docker compose up --build
```

- Demo: http://localhost:8080
- Dokumentasi API: http://localhost:8080/docs.html

Token penyelenggara untuk lingkungan lokal adalah `dev-token`.

Tanpa Docker, siapkan Go 1.27 dan PostgreSQL 17, lalu atur variabel berikut dan
jalankan `go run ./cmd/server`. Migrasi dijalankan otomatis saat server mulai.

| Variabel | Keterangan |
|---|---|
| `DATABASE_URL` | Wajib. URL koneksi PostgreSQL |
| `ORGANIZER_TOKEN` | Wajib. Token untuk membuat event dan check-in |
| `PORT` | Opsional, bawaan `8080` |
| `CLIENT_IP_HEADER` | Header IP asli dari reverse proxy, misalnya `X-Forwarded-For`. Kosongkan jika tanpa proxy |
| `SEED_DEMO` | `true` untuk membuat event contoh saat server mulai jika tidak ada event mendatang yang masih punya kursi |

## Deploy

`render.yaml` menyiapkan aplikasi di paket gratis [Render](https://render.com), dengan
database di [Neon](https://neon.com).

1. Buat project Neon di region Singapore, lalu salin connection string langsung
   (tanpa `-pooler`).
2. Di Render, pilih **New > Blueprint**, hubungkan repo ini, lalu isi `DATABASE_URL`
   dengan connection string tersebut.

Render men-deploy ulang setiap push ke `main` yang lolos CI. Di paket gratis, layanan
tidur setelah 15 menit tanpa pengunjung, dan kunjungan berikutnya menunggu sekitar
satu menit.

## Endpoint

| Method | Path | Token | Fungsi |
|---|---|---|---|
| `GET` | `/events` | | Daftar event mendatang |
| `POST` | `/events` | ya | Buat event dan kursinya |
| `GET` | `/events/{id}/seats` | | Status kursi |
| `POST` | `/events/{id}/holds` | | Tahan kursi |
| `POST` | `/holds/{id}/confirm` | | Konfirmasi dan terbitkan tiket |
| `DELETE` | `/holds/{id}` | | Batalkan |
| `POST` | `/tickets/{code}/check-in` | ya | Check-in |

## Mencegah kursi ganda

Partial unique index menjamin satu kursi hanya punya satu hold yang aktif atau
terkonfirmasi:

```sql
CREATE UNIQUE INDEX holds_one_live_per_seat
    ON holds (seat_id) WHERE status IN ('active', 'confirmed');
```

Alasan dan alternatifnya ada di [docs/design.md](docs/design.md).

## Batas pemakaian

- 5 permintaan per detik per IP, dengan lonjakan hingga 120.
- Maksimal 4 kursi tertahan per IP.

Keduanya menjawab `429 Too Many Requests`.

## Test

Test memakai PostgreSQL sungguhan dan dilewati jika `TEST_DATABASE_URL` kosong.

```sh
docker compose up -d db
docker compose exec db createdb -U postgres reservation_test
TEST_DATABASE_URL=postgres://postgres:postgres@localhost:5432/reservation_test go test ./...
```

Di PowerShell, atur variabelnya lebih dulu dengan `$env:TEST_DATABASE_URL = "..."`.

Skenario utamanya: 200 goroutine memperebutkan satu kursi melalui 40 koneksi database,
dan tepat satu yang berhasil. Kasus yang sama diuji pada kursi dengan hold kedaluwarsa,
konfirmasi ganda, dan check-in ganda.

## Keterbatasan

- Satu hold hanya untuk satu kursi.
- Rate limit disimpan di memori, jadi hitungannya terpisah jika server berjalan lebih dari satu.
- Batas dihitung per IP, jadi pengguna di satu jaringan berbagi jatah.
- Tidak ada akun pengunjung. ID hold berfungsi sebagai rahasia.
- Semua penyelenggara berbagi satu token.
