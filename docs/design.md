# Desain

## Masalah

Banyak orang memilih kursi yang sama pada waktu bersamaan. Satu kursi hanya boleh
menjadi milik satu orang, dan kursi yang ditahan tetapi tidak dikonfirmasi harus
kembali tersedia.

## Kebutuhan

- Penyelenggara membuat event beserta kursinya.
- Pengunjung menahan satu kursi selama 10 menit, lalu mengonfirmasi atau membatalkannya.
- Konfirmasi menerbitkan tiket dengan kode unik. Konfirmasi ulang mengembalikan tiket yang sama.
- Tiket hanya bisa dipakai check-in satu kali.

Di luar cakupan: pembayaran, akun pengunjung, dan pemesanan beberapa kursi sekaligus.

## Status hold

```mermaid
stateDiagram-v2
    [*] --> active: tahan kursi
    active --> confirmed: konfirmasi
    active --> cancelled: batalkan
    active --> expired: lewat 10 menit
```

## Keputusan

### Keunikan dijaga oleh database

Partial unique index pada `holds(seat_id)` untuk status `active` dan `confirmed`
membuat dua hold hidup untuk satu kursi mustahil tersimpan. Aplikasi cukup mencoba
`INSERT` dan menerjemahkan unique violation menjadi `409 Conflict`.

Alternatifnya adalah `SELECT ... FOR UPDATE` pada baris kursi. Cara itu juga benar,
tetapi hanya selama setiap jalur kode ingat mengambil lock. Index berlaku untuk semua
jalur, termasuk query manual.

### Kedaluwarsa tidak bergantung pada worker

Index tidak bisa memakai `now()` sebagai syarat, jadi hold yang lewat waktu masih
menempati index sampai statusnya berubah. Permintaan hold baru mengubah status hold
basi di kursi itu dalam transaksi yang sama sebelum `INSERT`. Worker periodik hanya
merapikan sisanya; jika worker mati, kursi tetap bisa dipesan.

### Konfirmasi mengunci baris hold

Konfirmasi mengambil `FOR UPDATE` pada hold, sehingga konfirmasi ganda, pembatalan,
dan kedaluwarsa diproses bergantian. `tickets.hold_id` juga unik sebagai pengaman.

### ID hold adalah rahasia

Tidak ada akun pengunjung. Siapa pun yang memegang UUID hold bisa mengonfirmasi atau
membatalkannya, jadi ID itu tidak pernah muncul di daftar kursi.

### Rate limit dan batas hold terpisah

Rate limit membatasi beban, tetapi lonjakan yang wajar pun cukup untuk menahan satu
ruangan penuh. Karena itu jumlah hold aktif per IP dibatasi tersendiri.

Rate limit memakai token bucket di memori: murah dan boleh hilang saat restart. Batas
hold dihitung di database karena harus tepat. Advisory lock per klien mencegah
permintaan paralel lolos dari hitungan yang sama.

IP diambil dari koneksi. Header proxy hanya dipercaya jika `CLIENT_IP_HEADER` diatur,
karena tanpa proxy siapa pun bisa memalsukannya.
