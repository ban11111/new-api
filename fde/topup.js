const mainOrigin = "https://starlace-ai.com";
const params = new URLSearchParams(location.search);
const embedded = window.parent !== window;
const pay = document.querySelector("#continue");
const zh = {
  "Wallet top-up": "账户充值",
  "Choose a top-up amount. Sign in to Xingzhi AI if prompted, then pay on Stripe.":
    "选择充值金额后通过 Stripe 支付。如有提示，请先登录星织 AI。",
  "Amount (CNY)": "充值金额（人民币）",
  "Selected amount": "已选金额",
  "Pay with Stripe →": "前往 Stripe 支付 →",
  "Opening Stripe…": "正在打开 Stripe…",
  "Checkout unavailable. Please try again.": "暂时无法发起支付，请重试。",
  "Stripe sandbox · No balance credited": "Stripe 沙盒 · 不计入正式余额",
};
let language = "en";
try {
  if (localStorage.getItem("fde.language") === "zh") language = "zh";
} catch {}
if (embedded) {
  document.body.classList.add("embedded");
  language = params.get("lang") === "zh" ? "zh" : "en";
  if (params.get("mode") === "sandbox")
    document.querySelector("legend").textContent =
      "Stripe sandbox · No balance credited";
}
i18next.init({
  lng: language,
  initAsync: false,
  fallbackLng: "en",
  keySeparator: false,
  resources: { en: { translation: {} }, zh: { translation: zh } },
});
const options = document.querySelector("#options");
const langButton = document.querySelector("#language");
const statusText = document.querySelector("#status");
const labels = Array.from(document.querySelectorAll("[data-text]"), (el) => [
  el,
  el.textContent.trim().replace(/\s+/g, " "),
]);
let amount = 10;
function select(value) {
  amount = value;
  for (const item of options.children)
    item.setAttribute("aria-pressed", String(value) === item.value);
  document.querySelector("output").value = "¥" + value;
  statusText.textContent = "";
}
for (const value of [10, 20, 50, 100, 200, 500]) {
  const option = document.createElement("button");
  option.textContent = "¥" + value;
  option.value = String(value);
  option.onclick = () => select(value);
  options.append(option);
}
function translate() {
  document.documentElement.lang = language === "zh" ? "zh-CN" : "en";
  for (const [el, key] of labels) el.textContent = i18next.t(key);
  document.title = "星织 AI · " + i18next.t("Wallet top-up");
  langButton.textContent = language === "zh" ? "EN" : "中文";
  langButton.lang = language === "zh" ? "en" : "zh-CN";
  if (statusText.textContent)
    statusText.textContent = i18next.t(
      "Checkout unavailable. Please try again.",
    );
}
langButton.onclick = () => {
  language = language === "en" ? "zh" : "en";
  i18next.changeLanguage(language);
  try {
    localStorage.setItem("fde.language", language);
  } catch {}
  translate();
};
let timer;
function resetCheckout() {
  clearTimeout(timer);
  pay.disabled = false;
  options.closest("fieldset").disabled = false;
  pay.textContent = i18next.t("Pay with Stripe →");
}
function failed() {
  resetCheckout();
  statusText.textContent = i18next.t("Checkout unavailable. Please try again.");
}
window.addEventListener("pageshow", resetCheckout);
window.addEventListener("message", (event) => {
  if (
    embedded &&
    event.origin === mainOrigin &&
    event.source === window.parent &&
    event.data?.type === "xingzhi.error"
  )
    failed();
});
pay.onclick = () => {
  if (pay.disabled) return;
  pay.disabled = true;
  options.closest("fieldset").disabled = true;
  pay.textContent = i18next.t("Opening Stripe…");
  statusText.textContent = "";
  timer = setTimeout(failed, 30000);
  if (embedded) {
    window.parent.postMessage({ type: "xingzhi.checkout", amount }, mainOrigin);
  } else {
    location.assign(mainOrigin + "/stripe-checkout?amount=" + amount);
  }
};
translate();
select(amount);
