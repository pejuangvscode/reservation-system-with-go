const $ = (id) => document.getElementById(id);
const RACE_SIZE = 50;

const messages = {
  seat_taken: "Kursi itu baru saja diambil orang lain.",
  hold_limit: "Kamu sudah menahan terlalu banyak kursi. Konfirmasi atau batalkan dulu.",
  rate_limited: "Terlalu banyak permintaan. Coba lagi sebentar.",
  hold_expired: "Waktu habis. Kursi sudah dilepas.",
  hold_cancelled: "Reservasi ini sudah dibatalkan.",
};

let events = [];
let seats = [];
let hold = JSON.parse(localStorage.getItem("hold"));
let busy = false;

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : {},
    body: body && JSON.stringify(body),
  });
  const data = res.status === 204 ? null : await res.json();
  if (!res.ok) {
    throw Object.assign(new Error(messages[data.error.code] ?? data.error.message), { status: res.status });
  }
  return data;
}

const label = (seat) => `${seat.row}${seat.number}`;
const eventId = () => $("event").value;

function setHold(next) {
  hold = next;
  if (hold) localStorage.setItem("hold", JSON.stringify(hold));
  else localStorage.removeItem("hold");
  renderHold();
}

function renderHold() {
  $("actions").hidden = !hold;
  $("countdown").hidden = !hold;
  if (hold) {
    $("ticket").hidden = true;
    $("message").textContent = `Kursi ${hold.label} ditahan untukmu.`;
    tick();
  }
}

function tick() {
  if (!hold) return;
  const seconds = Math.ceil((new Date(hold.expires_at) - Date.now()) / 1000);
  if (seconds <= 0) {
    setHold(null);
    $("message").textContent = messages.hold_expired;
    loadSeats().catch(showError);
    return;
  }
  $("countdown").textContent = `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

function renderSeats() {
  const names = { available: "tersedia", held: "ditahan", booked: "terisi", mine: "pilihanmu" };
  const focused = document.activeElement?.dataset.seat;
  const rows = Object.groupBy(seats, (seat) => seat.row);

  $("seats").replaceChildren(...Object.entries(rows).map(([name, items]) => {
    const row = document.createElement("div");
    row.className = "row";
    row.style.setProperty("--columns", items.length);
    row.append(name, ...items.map((seat) => {
      const status = hold?.seat_id === seat.id ? "mine" : seat.status;
      const button = document.createElement("button");
      button.className = `seat ${status}`;
      button.textContent = seat.number;
      button.dataset.seat = seat.id;
      button.disabled = status !== "available";
      button.setAttribute("aria-label", `Kursi ${label(seat)}, ${names[status]}`);
      button.onclick = () => run(() => holdSeat(seat));
      return button;
    }));
    return row;
  }));
  if (focused) document.querySelector(`[data-seat="${focused}"]`)?.focus();
}

async function loadSeats() {
  const id = eventId();
  const loaded = await api("GET", `/events/${id}/seats`);
  if (id !== eventId()) return;
  seats = loaded;
  renderSeats();
}

function showEvent() {
  const event = events.find((e) => String(e.id) === eventId());
  $("event-name").textContent = event.name;
  $("event-date").textContent = new Date(event.starts_at).toLocaleString("id-ID", { dateStyle: "full", timeStyle: "short" });
  return loadSeats();
}

function showError(error) {
  $("message").textContent = error.message;
}

async function run(action) {
  if (busy) return;
  busy = true;
  for (const id of ["confirm", "cancel", "race"]) $(id).disabled = true;
  try {
    await action();
  } catch (error) {
    if (hold && [404, 409, 410].includes(error.status)) setHold(null);
    showError(error);
  }
  await loadSeats().catch(showError);
  for (const id of ["confirm", "cancel", "race"]) $(id).disabled = false;
  busy = false;
}

async function holdSeat(seat) {
  if (hold) {
    $("message").textContent = `Konfirmasi atau batalkan kursi ${hold.label} dulu.`;
    return;
  }
  const created = await api("POST", `/events/${eventId()}/holds`, { seat_id: seat.id });
  setHold({ ...created, label: label(seat) });
}

async function confirmHold() {
  const ticket = await api("POST", `/holds/${hold.id}/confirm`);
  $("message").textContent = `Kursi ${hold.label} sudah jadi milikmu. Simpan kode tiket ini:`;
  setHold(null);
  $("ticket").textContent = ticket.code;
  $("ticket").hidden = false;
}

async function cancelHold() {
  await api("DELETE", `/holds/${hold.id}`);
  setHold(null);
  $("message").textContent = "Reservasi dibatalkan. Pilih kursi lain.";
}

async function runRace() {
  await loadSeats();
  const free = seats.filter((seat) => seat.status === "available");
  if (free.length === 0) throw new Error("Tidak ada kursi kosong untuk simulasi.");
  const seat = free[Math.floor(Math.random() * free.length)];

  const start = performance.now();
  const results = await Promise.allSettled(Array.from({ length: RACE_SIZE }, () =>
    api("POST", `/events/${eventId()}/holds`, { seat_id: seat.id })));
  const elapsed = Math.round(performance.now() - start);

  const won = results.filter((r) => r.status === "fulfilled");
  const lost = results.filter((r) => r.reason?.status === 409);
  $("race-seat").textContent = label(seat);
  $("race-won").textContent = won.length;
  $("race-lost").textContent = lost.length;
  $("race-failed").textContent = RACE_SIZE - won.length - lost.length;
  $("race-time").textContent = `${elapsed} ms`;
  $("race-result").hidden = false;

  await Promise.all(won.map((r) => api("DELETE", `/holds/${r.value.id}`)));
}

$("event").onchange = () => showEvent().catch(showError);
$("confirm").onclick = () => run(confirmHold);
$("cancel").onclick = () => run(cancelHold);
$("race").onclick = () => run(runRace);

setInterval(tick, 1000);
setInterval(() => {
  if (!document.hidden && !busy && events.length) loadSeats().catch(showError);
}, 5000);

try {
  events = await api("GET", "/events");
  if (events.length === 0) {
    $("event-name").textContent = "Belum ada event";
    $("race").disabled = true;
  } else {
    $("event").replaceChildren(...events.map((e) => new Option(e.name, e.id)));
    $("event").value = (events.find((e) => e.available_seats > 0) ?? events[0]).id;
    renderHold();
    await showEvent();
  }
} catch (error) {
  showError(error);
}
