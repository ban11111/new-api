// Only ?edit=1 reads this browser's draft. Public visitors always use catalog.json.
$("#edit").onclick = () => {
  show(t("Edit catalog"));
  const draft = structuredClone(catalog);
  const section = element("select");
  section.ariaLabel = t("Edit catalog");
  section.add(new Option(t("Website"), "site"));
  for (const s of services) section.add(new Option(s[language].name, s.id));
  section.add(new Option("Stripe", "stripe"));
  const form = element("form");
  form.className = "editor";
  const message = element("p");
  message.role = "status";
  $("#content").append(section, form, message);
  function field(label, target, key, type = "text") {
    const wrapper = element("label", label);
    const input = element(type === "textarea" ? "textarea" : "input");
    if (type !== "textarea") input.type = type;
    if (type === "number") {
      input.min = 1;
      input.max = 10000000;
    }
    if (type === "email")
      input.pattern = "[a-zA-Z0-9._+\\-]+@[a-zA-Z0-9.\\-]+\\.[a-zA-Z]{2,}";
    input.required = true;
    input.value = target[key];
    input.oninput = () => {
      input.setCustomValidity(input.value.trim() ? "" : t("Required"));
      target[key] =
        type === "number" ? input.valueAsNumber : input.value.trim();
    };
    wrapper.append(input);
    form.append(wrapper);
  }
  let pendingLink = null;
  function validate() {
    if (!form.reportValidity()) return false;
    pendingLink?.();
    return true;
  }
  let current = "site";
  section.onchange = () => {
    if (!validate()) {
      section.value = current;
      return;
    }
    pendingLink = null;
    current = section.value;
    form.replaceChildren();
    if (current === "site") {
      field(t("Page title"), draft[language], "title");
      field(t("Introduction"), draft[language], "intro", "textarea");
      field(t("Contact email"), draft, "contact", "email");
    } else if (current === "stripe") {
      form.append(
        element(
          "p",
          t(
            "Enter a total and its matching Stripe Payment Link. Leave the link blank to remove it.",
          ),
        ),
      );
      const code = element("select");
      code.ariaLabel = t("Currency");
      code.add(new Option("SGD", "SGD"));
      code.add(new Option("RMB", "CNY"));
      code.value = currency;
      const amount = element("input");
      amount.type = "number";
      amount.min = 1;
      amount.max = 10000000;
      amount.placeholder = t("Total");
      amount.ariaLabel = t("Total");
      const url = element("input");
      url.type = "url";
      url.ariaLabel = "Stripe Payment Link";
      url.placeholder = "https://buy.stripe.com/…";
      url.pattern = "https://buy\\.stripe\\.com/[a-zA-Z0-9_]+";
      const list = element("div");
      function refresh() {
        list.replaceChildren();
        for (const [value, link] of Object.entries(
          draft.stripeLinks[code.value],
        )) {
          list.append(
            button(code.value + " " + value, () => {
              amount.value = value;
              url.value = link;
            }),
          );
        }
      }
      let previous = code.value;
      code.onchange = () => {
        const next = code.value;
        code.value = previous;
        if (!validate()) return;
        code.value = previous = next;
        amount.value = url.value = "";
        refresh();
      };
      amount.oninput = () => {
        url.value = draft.stripeLinks[code.value][amount.valueAsNumber] ?? "";
      };
      url.oninput = () => {
        amount.required = !!url.value;
      };
      pendingLink = () => {
        if (!amount.value) return;
        const links = draft.stripeLinks[code.value];
        if (url.value) links[amount.valueAsNumber] = url.value;
        else delete links[amount.valueAsNumber];
        amount.value = url.value = "";
        amount.required = false;
        refresh();
      };
      form.append(code, amount, url, button(t("Apply link"), validate), list);
      refresh();
    } else {
      const s = draft.services.find((item) => item.id === current);
      const copy = s[language];
      field(t("Service name"), copy, "name");
      if (s.price) {
        field("SGD", s.price, "SGD", "number");
        field("RMB", s.price, "CNY", "number");
        field(t("Unit"), copy, "unit");
      }
      field(t("Summary"), copy, "summary", "textarea");
      field(t("Format"), copy, "format");
      field(t("Duration"), copy, "duration");
      field(t("Scope"), copy, "scope", "textarea");
      field(t("What you get"), copy, "deliverable", "textarea");
    }
  };
  section.onchange();
  form.onsubmit = (event) => event.preventDefault();
  $("#actions").append(
    button(t("Export JSON"), () => {
      if (!validate()) return;
      const link = element("a");
      link.href = URL.createObjectURL(
        new Blob([JSON.stringify(draft, null, 2) + "\n"], {
          type: "application/json",
        }),
      );
      link.download = "catalog.json";
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 30000);
    }),
    button(
      t("Save locally"),
      () => {
        if (!validate()) return;
        try {
          localStorage.setItem(draftKey, JSON.stringify(draft));
        } catch {
          message.textContent = t(
            "Local storage unavailable. Export JSON instead.",
          );
          return;
        }
        Object.assign(catalog[language], draft[language]);
        catalog.contact = draft.contact;
        catalog.stripeLinks = draft.stripeLinks;
        services.forEach((service, index) =>
          Object.assign(service, draft.services[index]),
        );
        translate();
        dialog.close();
      },
      "primary",
    ),
  );
};
