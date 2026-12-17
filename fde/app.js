const $ = (selector) => document.querySelector(selector);

let language = "en";
let currency = "SGD";
let brief = "";
const editing = new URLSearchParams(location.search).get("edit") === "1";
const draftKey = "fde.catalog.v1";

try {
  if (localStorage.getItem("fde.currency") === "CNY") currency = "CNY";
  if (localStorage.getItem("fde.language") === "zh") language = "zh";
} catch {}
i18next.init({
  lng: language,
  fallbackLng: "en",
  initAsync: false,
  keySeparator: false,
  nsSeparator: false,
  resources: { en: { translation: {} }, zh: { translation: chinese } },
});
const t = (key) => i18next.t(key);
const money = (value) =>
  new Intl.NumberFormat(document.documentElement.lang, {
    style: "currency",
    currency,
    currencyDisplay: "code",
    maximumFractionDigits: 0,
    minimumFractionDigits: 0,
  }).format(value);
let catalog,
  failed = false;
const labels = Array.from(document.querySelectorAll("[data-text]"), (el) => [
  el,
  el.textContent.trim(),
]);
function translate() {
  const english = language === "en";
  document.documentElement.lang = english ? "en" : "zh-CN";
  for (const [el, key] of labels) el.textContent = t(key);
  $("#language").textContent = english ? "中文" : "EN";
  $("#language").lang = english ? "zh-CN" : "en";
  $("#currency").ariaLabel = t("Currency");
  $("#currency").value = currency;
  $("#menu").ariaLabel = t("Menu");
  $("#close").ariaLabel = t("Close");
  $("#cart").ariaLabel = t("Cart") + " " + selected.size;
  $("#cards").ariaLabel = t("Services");
  $("h1").textContent =
    catalog?.[language].title ?? t("AI Consulting & Training");
  document.title = t("Arcbridge") + " FDE · " + $("h1").textContent;
  if (catalog) {
    $("#intro").textContent = catalog[language].intro;
    $("#support").textContent = catalog.contact;
    $("#support").href = "mailto:" + catalog.contact;
    render();
  } else if (failed) {
    $("#cards").replaceChildren(
      element(
        "p",
        t(
          "Could not load the catalog. Check your connection or the catalog format.",
        ),
      ),
      button(t("Retry"), load),
    );
  } else $("#cards").textContent = t("Loading services…");
}
$("#language").onclick = () => {
  language = language === "en" ? "zh" : "en";
  i18next.changeLanguage(language);
  try {
    localStorage.setItem("fde.language", language);
  } catch {}
  translate();
};
$("#currency").onchange = (event) => {
  currency = event.target.value;
  try {
    localStorage.setItem("fde.currency", currency);
  } catch {}
  if (catalog) render();
};
const dialog = $("dialog");
let services = [],
  category = "All";
const selected = new Map();
function element(tag, label = "", className = "") {
  const el = document.createElement(tag);
  el.textContent = label;
  el.className = className;
  return el;
}
function button(label, action, style = "") {
  const el = element("button", label, style);
  el.type = "button";
  el.onclick = action;
  return el;
}
function show(title) {
  $("#content").inert = false;
  $("#title").textContent = title;
  $("#content").replaceChildren();
  $("#actions").replaceChildren();
  if (!dialog.open) dialog.showModal();
  $("#content").scrollTop = 0;
  $("#close").focus();
}
$("#close").onclick = () => dialog.close();
function render() {
  $("#count").textContent = selected.size;
  $("#cart").ariaLabel = t("Cart") + " " + selected.size;
  $("#filters").replaceChildren();
  for (const name of new Set(["All", ...services.map((s) => s.type)])) {
    const filter = button(t(name), () => {
      category = name;
      render();
      $("#filters [aria-pressed=true]").focus({ preventScroll: true });
    });
    filter.setAttribute("aria-pressed", name === category);
    $("#filters").append(filter);
  }
  $("#cards").replaceChildren();
  for (const s of services) {
    if (category !== "All" && category !== s.type) continue;
    const card = element("article");
    const top = element("div", "", "bar");
    top.innerHTML = illustration(s.id);
    top.append(element("span", t(s.type), "badge"));
    const bottom = element("div", "", "bar");
    const price = element(
      "strong",
      s.price ? money(s.price[currency]) : t("By quote"),
    );
    if (s.price) price.append(element("span", " / " + s[language].unit));
    const add = button(
      selected.has(s) ? "✓" : s.price ? "＋" : "↗",
      () => (selected.has(s) ? cart() : s.price ? choose(s) : details(s)),
      "add",
    );
    add.ariaLabel =
      (selected.has(s)
        ? t("View cart")
        : s.price
          ? t("Add to cart")
          : t("Custom project ↗")) +
      " " +
      s[language].name;
    bottom.append(price, add);
    const title = element("h3");
    title.append(button(s[language].name, () => details(s)));
    card.append(
      top,
      title,
      element("p", s[language].summary),
      element(
        "div",
        s[language].format + "　·　" + s[language].duration,
        "meta",
      ),
      bottom,
    );
    $("#cards").append(card);
  }
}
function choose(s) {
  selected.set(s, 1);
  render();
  cart();
}
function details(s) {
  show(s[language].name);
  const scope = s.price ? $("#content") : element("details");
  if (!s.price) scope.append(element("summary", t("Format & scope")));
  scope.append(
    ...(s.price
      ? [element("p", s[language].summary), element("h3", t("Format & scope"))]
      : []),
    element("p", s[language].format + " · " + s[language].duration),
    element("p", s[language].scope),
    element("h3", t("What you get")),
    element("p", s[language].deliverable),
  );
  if (!s.price) {
    const mail = element("a", t("Email us"), "primary");
    const label = element("label", t("Project brief (optional)"));
    const input = element("textarea");
    input.rows = 3;
    input.maxLength = 2000;
    input.value = brief;
    input.oninput = () => {
      brief = input.value;
      mail.href =
        "mailto:" +
        catalog.contact +
        "?subject=" +
        encodeURIComponent(
          t("Arcbridge FDE · Service inquiry") + " · " + s[language].name,
        ) +
        "&body=" +
        encodeURIComponent(brief.trim());
    };
    label.append(input);
    input.oninput();
    $("#content").append(
      element("p", s[language].summary),
      label,
      element("p", catalog.contact),
      scope,
    );
    $("#actions").append(element("strong", t("By quote")), mail);
    return;
  }
  $("#actions").append(
    element("strong", money(s.price[currency]) + " / " + s[language].unit),
    selected.has(s)
      ? button(t("View cart"), cart, "primary")
      : button(t("Add to cart ＋"), () => choose(s), "primary"),
  );
}
function cart() {
  show(t("Cart"));
  if (!selected.size) {
    $("#content").append(
      element("p", t("Your cart is empty. Add a service to estimate costs.")),
    );
    $("#actions").append(
      button(
        t("Browse services"),
        () => {
          dialog.close();
          location.hash = "services";
        },
        "primary",
      ),
    );
    return;
  }
  const total = element("strong");
  const items = [...selected.keys()];
  const mail = element("a", t("Email us"), "mail");
  const label = element("label", t("Contact email for payment"));
  const email = element("input");
  email.type = "email";
  email.autocomplete = "email";
  email.oninput = () => email.setCustomValidity("");
  email.required = true;
  email.maxLength = 254;
  email.pattern = ".+@.+\\..+";
  email.placeholder = "you@example.com";
  email.setAttribute("aria-describedby", "email-help");
  const help = element(
    "p",
    t(
      "We’ll send this email to Stripe so we can contact you about your order.",
    ),
  );
  help.id = "email-help";
  label.append(email);
  const status = element("p", t("Test only. No charge or booking."));
  status.setAttribute("role", "status");
  let requestId;
  const sandbox = button(
    t("Stripe sandbox"),
    async () => {
      const controller = new AbortController();
      dialog.onclose = () => controller.abort();
      sandbox.disabled = pay.disabled = true;
      $("#content").inert = true;
      status.textContent = t("Opening Stripe…");
      const body = JSON.stringify({
        currency,
        items: items.map((s) => ({ id: s.id, quantity: selected.get(s) })),
      });
      try {
        requestId ??= crypto.randomUUID();
        const response = await fetch("/api/checkout", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Idempotency-Key": requestId,
          },
          body,
          signal: AbortSignal.any([
            controller.signal,
            AbortSignal.timeout(25000),
          ]),
        });
        if (!response.ok) throw Error();
        const data = await response.json();
        if (
          data.sandbox !== true ||
          data.amount_minor !== sum * 100 ||
          data.currency !== currency.toLowerCase() ||
          new URL(data.url).origin !== "https://checkout.stripe.com"
        )
          throw Error();
        if (dialog.open && sandbox.isConnected && !controller.signal.aborted) {
          status.textContent = t("Test only. No charge or booking.");
          location.assign(data.url);
        }
      } catch {
        status.textContent = t("Sandbox unavailable. Try again.");
      } finally {
        if (sandbox.isConnected) {
          dialog.onclose = null;
          $("#content").inert = false;
          sandbox.disabled = pay.disabled = false;
        }
      }
    },
    "primary",
  );
  const pay = button(
    t("Pay with Stripe"),
    () => {
      email.setCustomValidity("");
      if (!email.validity.valid) {
        email.setCustomValidity(t("Enter a valid email address to pay."));
        email.reportValidity();
        return;
      }
      const checkout = new URL(catalog.stripeLinks[currency][sum]);
      checkout.searchParams.set("prefilled_email", email.value);
      location.assign(checkout.href);
    },
    "primary",
  );
  let sum = 0;
  function update() {
    sum = 0;
    for (const [s, n] of selected) sum += s.price[currency] * n;
    requestId = undefined;
    const link = catalog.stripeLinks?.[currency]?.[sum];
    const available =
      !editing &&
      typeof link === "string" &&
      /^https:\/\/buy\.stripe\.com\/[A-Za-z0-9_]+$/.test(link);
    label.hidden = help.hidden = pay.hidden = !available;
    sandbox.classList.toggle("primary", !available);
    total.textContent = t("Total") + " " + money(sum);
    const body = items.map(
      (s) =>
        s[language].name +
        " × " +
        selected.get(s) +
        " — " +
        money(s.price[currency] * selected.get(s)),
    );
    body.push(total.textContent);
    mail.href =
      "mailto:" +
      catalog.contact +
      "?subject=" +
      encodeURIComponent(
        t("Arcbridge FDE · Service inquiry") + " (" + currency + ")",
      ) +
      "&body=" +
      encodeURIComponent(body.join("\r\n"));
  }
  update();
  for (const s of items) {
    const row = element("div", "", "row");
    const info = element("div", s[language].name);
    const subtotal = element("p");
    info.append(subtotal);
    const qty = element("span");
    const minus = button("−", () => adjust(-1));
    const plus = button("+", () => adjust(1));
    const remove = button("×", () => {
      selected.delete(s);
      render();
      cart();
    });
    minus.ariaLabel = t("Decrease quantity for") + " " + s[language].name;
    plus.ariaLabel = t("Increase quantity for") + " " + s[language].name;
    remove.ariaLabel = t("Remove") + " " + s[language].name;
    function adjust(delta) {
      const count = selected.get(s) + delta;
      selected.set(s, count);
      qty.textContent = count;
      minus.disabled = count === 1;
      plus.disabled = count === 99;
      subtotal.textContent =
        money(s.price[currency]) +
        " / " +
        s[language].unit +
        " · " +
        money(count * s.price[currency]);
      update();
    }
    adjust(0);
    row.append(info, minus, qty, plus, remove);
    $("#content").append(row);
  }
  $("#content").append(
    label,
    help,
    element("p", t("Cloud fees and travel are extra. Confirm dates by email.")),
  );
  const summary = element("div", "", "summary");
  summary.append(total);
  $("#actions").append(summary, mail, pay);
  if (!editing) {
    summary.append(status);
    $("#actions").append(sandbox);
  }
}
$("#cart").onclick = cart;
const pages = () => ({
  flow: [
    [
      t("01  Choose services"),
      t(
        "Choose training, consulting or on-site support and adjust quantities in your cart.",
      ),
    ],
    [
      t("02  Agree on scope"),
      t("Email us to confirm your goals, group size, environment and dates."),
    ],
    [
      t("03  Delivery and handover"),
      t(
        "Once dates are agreed, we run the workshop or integration session and hand over the materials listed for each service.",
      ),
    ],
  ],
  faq: [
    [
      t("Are model fees and travel included?"),
      t(
        "Prices cover teaching or engineering time. Model usage and cloud resources are billed separately. Agree on travel expenses in advance.",
      ),
    ],
    [
      t("Do you need production access?"),
      t(
        "Courses use sample data. Bring sanitized materials to consultations. You control your own cloud account.",
      ),
    ],
    [
      t("Can I pay online?"),
      t(
        "Use Stripe when a payment link is available for your total. Otherwise, email us to confirm the price.",
      ),
    ],
  ],
});
for (const el of document.querySelectorAll("[data-info]"))
  el.onclick = () => {
    show(el.textContent);
    for (const [title, body] of pages()[el.dataset.info])
      $("#content").append(element("h3", title), element("p", body));
  };
$("#menu").onclick = () => {
  show(t("Navigation"));
  $("#content").append(
    button(t("Services"), () => {
      dialog.close();
      location.hash = "services";
    }),
  );
  for (const link of document.querySelectorAll("nav button"))
    $("#content").append(button(link.textContent, link.onclick));
};
async function load() {
  failed = false;
  translate();
  try {
    const res = await fetch("./catalog.json", { cache: "no-cache" });
    if (!res.ok) throw Error();
    const original = await res.json();
    let data = original;
    if (editing) {
      try {
        data = JSON.parse(localStorage.getItem(draftKey)) ?? original;
      } catch {}
    }

    const valid = (item, fields) =>
      fields.every((k) => typeof item?.[k] === "string" && item[k].trim());
    const languages = ["en", "zh"];
    if (
      !languages.every((lang) => valid(data[lang], ["title", "intro"])) ||
      !/^[a-zA-Z0-9._+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$/.test(data.contact) ||
      !data.services.length ||
      data.services.some(
        (s) =>
          (s.id === "custom"
            ? s.price !== null
            : !["SGD", "CNY"].every(
                (code) =>
                  Number.isSafeInteger(s.price?.[code]) &&
                  s.price[code] > 0 &&
                  s.price[code] <= 10000000,
              )) ||
          !valid(s, ["id", "type"]) ||
          !languages.every((lang) =>
            valid(s[lang], [
              "name",
              "summary",
              "format",
              "duration",
              ...(s.price ? ["unit"] : []),
              "scope",
              "deliverable",
            ]),
          ),
      ) ||
      new Set(data.services.map((s) => s.id)).size !== data.services.length
    )
      throw Error();
    catalog = data;
    if (editing) $("#editing").hidden = false;
    services = data.services;
    const custom = services.find((s) => s.id === "custom");
    if (custom) {
      $("#custom").hidden = false;
      $("#custom").onclick = () => details(custom);
    }
  } catch {
    failed = true;
  }
  translate();
}
load();
