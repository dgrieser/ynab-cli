"use strict";
const $ = i => document.getElementById(i), form = $("f"), text = JSON.parse(form.dataset.text),
  rows = [...document.querySelectorAll("tr[data-d]")], lang = document.documentElement.lang,
  money = v => (v / 1000).toLocaleString(lang, form.dataset.currency ? {style: "currency", currency: form.dataset.currency} : {}),
  norm = s => s.toLowerCase().replace(/−/g, "-").replace(/\s+/g, " "),
  thousands = lang == "de" ? /\./g : /,/g;

// Amounts are found with and without the thousands separator and the symbol.
for (const r of rows) {
  const plain = r.cells[2].cloneNode(true);
  plain.querySelectorAll(".cur").forEach(e => e.remove());
  r.find = norm([r.textContent, r.dataset.find, plain.textContent, plain.textContent.replace(thousands, "")].join(" "));
}

function filter() {
  const words = norm($("q").value).split(" ").filter(Boolean), kind = $("a").value, account = $("k").value, from = $("h").checked,
    n = new Date, today = [n.getFullYear(), n.getMonth() + 1, n.getDate()].map(x => String(x).padStart(2, "0")).join("-");
  let count = 0, inn = 0, out = 0, card = 0, day = "";
  for (const r of rows) {
    const d = r.dataset, b = +d.b, c = +d.c,
      show = words.every(w => r.find.includes(w)) && (!kind || (kind[0] == "-" ? d.a != kind.slice(1) : d.a == kind)) &&
        (!account || d.k.includes(account)) && (!from || d.d >= today);
    r.classList.toggle("today", d.d == today);
    r.hidden = !show;
    if (!show) continue;
    r.classList.toggle("newday", d.d != day);
    day = d.d;
    count++;
    card -= c;
    if (b > 0) inn += b; else out -= b;
  }
  const on = words.length || kind || account || from, name = i => $(i).value && $(i).selectedOptions[0].text;
  $("start").hidden = !!on;
  $("by").textContent = on ? text.selection + ": " + [words.length && `${text.query} “${$("q").value.trim()}”`, name("a"), name("k"), from && text.fromToday].filter(Boolean).join(", ") : "";
  $("sum").textContent = on ? [count + " " + (count == 1 ? text.entry : text.entries), inn && text.income + " " + money(inn), out && text.off + " " + money(out), card && text.by + " " + money(card)].filter(Boolean).join(" · ") : "";
}

$("print").onclick = () => print();
form.hidden = false;
form.oninput = filter;
form.onsubmit = e => e.preventDefault();
form.onreset = () => setTimeout(filter);
filter();
