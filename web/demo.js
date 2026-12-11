"use strict";
const form = document.querySelector("#transfer");
const amount = document.querySelector("#amount");
const from = document.querySelector("#from");
const submit = document.querySelector("#submit");
const retry = document.querySelector("#retry");
const status = document.querySelector("#status");
let latest = null;
let busy = false;
let pending = false;
const money = new Intl.NumberFormat("es-PA", {style:"currency",currency:"USD"});
const names = { checking:"Corriente de prueba", savings:"Ahorro de prueba" };

function renderList(id, items) {
  const container = document.querySelector(id);
  container.replaceChildren(...items.map((value) => {
    const item = document.createElement("li");
    item.textContent = value;
    return item;
  }));
}

async function refresh() {
  const res = await fetch("/api/ledger");
  if (!res.ok) throw new Error("No fue posible consultar el historial.");
  const state = await res.json();
  renderList("#accounts", state.accounts.map((a) => a.name + ": " + money.format(a.balanceCents / 100)));
  renderList("#history", state.history.length ? state.history.map((t) =>
    t.id + " · " + money.format(t.cents / 100) + " · " + names[t.from] + " → " + names[t.to] +
    " · " + t.entries.map((e) => (e.deltaCents >= 0 ? "+" : "−") + money.format(Math.abs(e.deltaCents) / 100)).join(" / ")
  ) : ["Aún no hay movimientos."]);
}

async function sendLast() {
  if (!latest || busy) return;
  busy = true;
  submit.disabled = true;
  retry.disabled = true;
  status.textContent = "Enviando simulación…";
  try {
    const result = await fetch("/api/transfers", {
      method:"POST", headers:{"Content-Type":"application/json","Idempotency-Key":latest.key},body:JSON.stringify(latest.input)
    });
    const payload = await result.json();
    pending = false;
    if (!result.ok) {
      status.textContent = payload.error || "No se realizó la simulación.";
      latest = null;
      return;
    }
    status.textContent = payload.replayed ?
      "Se recuperó " + payload.transfer.id + ". No se creó otro movimiento." :
      "Transferencia ficticia registrada: " + payload.transfer.id + ".";
    try { await refresh(); } catch { status.textContent += " No se pudo actualizar el historial."; }
  } catch {
    pending = true;
    status.textContent = "No se confirmó el resultado. Reintenta la misma operación antes de iniciar otra.";
  } finally {
    busy = false;
    submit.disabled = pending;
    retry.disabled = !latest;
  }
}

form.addEventListener("submit", (event) => {
  event.preventDefault();
  if (pending || busy) return;
  const cents = amount.valueAsNumber;
  if (!Number.isSafeInteger(cents) || cents < 1 || cents > 1000) {
    status.textContent = "Ingresa entre 1 y 1000 centavos enteros.";
    return;
  }
  const origin = from.value;
  latest = { key:crypto.randomUUID(),input:{from:origin,to:origin === "checking" ? "savings" : "checking",cents} };
  void sendLast();
});

retry.addEventListener("click", () => void sendLast());
refresh().catch((error) => { status.textContent = error.message; });
