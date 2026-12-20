// Orthographic projection shared by the exploded assembly and catalog drawings.
function illustration(kind) {
  const hero = kind === "hero";
  const ink = "#232322",
    red = "#ff5329";
  let drawing = "";
  function line(x, y, u, v, dashed = false, color = ink) {
    drawing +=
      '<path d="M' +
      x +
      " " +
      y +
      "L" +
      u +
      " " +
      v +
      '" stroke="' +
      color +
      '" ' +
      (dashed ? 'stroke-dasharray="4 5"' : "") +
      "/>";
  }
  function block(x, y, w, h, accent = false, grid = 1) {
    const fills = accent
      ? [red, "#ff754a", "#db3815"]
      : ["#faf9f4", "#efeee9", "#cbc9c3"];
    drawing +=
      '<path fill="' +
      fills[1] +
      '" d="M' +
      x +
      " " +
      y +
      "l" +
      w +
      " " +
      w / 2 +
      "v" +
      h +
      "l-" +
      w +
      " -" +
      w / 2 +
      'z"/>';
    drawing +=
      '<path fill="' +
      fills[2] +
      '" d="M' +
      (x + w) +
      " " +
      (y + w / 2) +
      "l" +
      w +
      " -" +
      w / 2 +
      "v" +
      h +
      "l-" +
      w +
      " " +
      w / 2 +
      'z"/>';
    drawing +=
      '<path fill="' +
      fills[0] +
      '" d="M' +
      x +
      " " +
      y +
      "l" +
      w +
      " -" +
      w / 2 +
      " " +
      w +
      " " +
      w / 2 +
      " -" +
      w +
      " " +
      w / 2 +
      'z"/>';
    for (let i = 1; i < grid; i++) {
      let a = (w * i) / grid;
      line(x + a, y - a / 2, x + w + a, y + (w - a) / 2);
      line(x + a, y + a / 2, x + w + a, y - (w - a) / 2);
      for (let b of [a, 2 * w - a])
        line(x + b, y + a / 2, x + b, y + a / 2 + h);
    }
  }
  if (hero) {
    for (let i = -3; i <= 3; i++) {
      line(15, 190 + i * 37, 515, -60 + i * 37, false, "#dfded7");
      line(15, 18 + i * 37, 515, 268 + i * 37, false, "#dfded7");
    }
    for (let [x, y] of [
      [60, 95],
      [128, 286],
      [444, 62],
      [498, 234],
      [349, 316],
    ]) {
      line(x - 5, y, x + 5, y);
      line(x, y - 5, x, y + 5);
    }
    for (let x of [146, 270, 394]) line(x, 38, x, 302, true);
    block(146, 232, 124, 15, false, 8);
    block(146, 173, 124, 24, true, 4);
    for (let depth = 0; depth <= 4; depth++)
      for (let i = 0; i < 3; i++) {
        let j = depth - i;
        if (j < 0 || j > 2) continue;
        let offset = i === 1 && j === 1 ? 29 : i === 0 && j === 2 ? 14 : 0;
        block(
          232 + (i - j) * 43,
          60 + depth * 21.5 - offset,
          38,
          34,
          i === 1 && j === 1,
          1,
        );
      }
    for (let [x, y, u, v] of [
      [170, 126, 84, 83],
      [341, 169, 451, 114],
      [310, 254, 422, 310],
    ]) {
      line(x, y, u, v, true);
      line(u, v, u + (x < u ? 44 : -44), v);
      drawing +=
        '<circle fill="' + red + '" cx="' + x + '" cy="' + y + '" r="4"/>';
    }
  } else {
    switch (kind) {
      case "intro":
        block(4, 36, 10, 9);
        block(20, 25, 10, 9, true);
        block(36, 14, 10, 9);
        break;
      case "workshop":
        block(7, 37, 23, 6);
        block(7, 25, 23, 6, true);
        block(7, 13, 23, 6);
        break;
      case "agent":
        block(19, 9, 11, 12, true);
        block(4, 22, 11, 12);
        block(34, 22, 11, 12);
        block(19, 34, 11, 12);
        break;
      case "cloud":
        block(5, 34, 25, 8);
        block(5, 22, 25, 8, false, 3);
        block(20, 9, 10, 11, true);
        break;
      case "rag":
        block(8, 35, 22, 8, false, 3);
        block(8, 21, 22, 8);
        block(8, 13, 22, 6, true, 3);
        break;
      case "review":
        block(7, 26, 23, 16, false, 3);
        block(23, 14, 8, 10, true);
        break;
      case "custom":
        block(4, 30, 26, 9, false, 2);
        block(6, 22, 11, 10);
        block(32, 22, 11, 10);
        block(19, 9, 11, 10, true);
        break;
      default:
        block(7, 31, 23, 9, true);
        block(15, 14, 15, 20);
    }
  }
  return (
    '<svg aria-hidden="true" viewBox="' +
    (hero ? "0 0 530 340" : "0 0 60 60") +
    '" fill="none" stroke="' +
    ink +
    '" stroke-width="' +
    (hero ? 0.94 : 1.25) +
    '" stroke-linejoin="round">' +
    drawing +
    "</svg>"
  );
}
document.querySelector("#art").innerHTML = illustration("hero");
