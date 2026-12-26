const { test, expect } = require('@playwright/test');
const { login, open, SAVE } = require('./helpers');

function isDocumentWrite(request) {
  const path = new URL(request.url()).pathname;
  if (request.method() !== 'POST') return false;
  if (path.endsWith('/form-close-intent')) {
    return ['save', 'post'].includes(request.headers()['x-onebase-close-mode']);
  }
  return /^\/ui\/document\/[^/]+\/(new|[\da-f-]{36})$/i.test(path);
}

for (const action of [
  { title: 'Записать', selector: SAVE },
  { title: 'ОК', selector: 'button[data-ob-close-reason="ok"]' },
]) {
  test(action.title + ': незавершённая ссылка выделена и запись возможна после выбора', async ({ page }) => {
    await login(page);
    await open(page, '/ui/document/РеализацияТоваров/new');
    await page.locator('select[name="Покупатель"]').selectOption({ index: 1 });
    await page.locator('select[name="Склад"]').selectOption({ index: 1 });
    await page.locator('.managed-tab-btn').getByText('Товары', { exact: true }).click();

    const grid = page.locator('.ob-grid[data-sg-tp="Товары"]');
    const add = page.locator('[data-ob-grid-add], [data-ob-rowadd], [data-ob-add-tp]').filter({ visible: true }).first();
    const notice = page.locator('[data-ob-grid-validation]');
    const editor = grid.locator('.slick-cell.editable input');
    const button = page.locator(action.selector);
    const writes = [];
    page.on('request', request => { if (isDocumentWrite(request)) writes.push(request); });

    await add.click();
    await editor.fill('нет-такой-номенклатуры-ob-grid-validation');
    await button.click();

    await expect(notice).toBeVisible();
    await expect(notice).toHaveText('Строка 1, «Номенклатура». Значение не выбрано из списка.');
    await expect(editor).toHaveAttribute('aria-invalid', 'true');
    await expect(editor).toBeFocused();
    await expect(grid.locator('.slick-cell.invalid')).toHaveCSS('outline-style', 'solid');
    expect(writes).toHaveLength(0);

    // Repeated clicks reuse the same alert. Dismissing an edit with Escape
    // removes the alert and leaves the original value untouched.
    await button.click();
    await expect(notice).toHaveCount(1);
    await expect(button).toBeEnabled();
    expect(writes).toHaveLength(0);
    await editor.press('Escape');
    if (await editor.count()) await editor.press('Escape');
    await expect(notice).toBeHidden();
    await expect(grid.locator('.slick-cell.invalid')).toHaveCount(0);

    await grid.locator('.slick-row .slick-cell').first().dblclick();
    const option = page.locator('[data-ob-ref-list="Номенклатура"] [data-id]:not([data-ob-ref-disabled])').first();
    const selected = await option.getAttribute('data-id');
    await option.click();
    await expect(notice).toBeHidden();
    await expect(grid.locator('.slick-cell.invalid')).toHaveCount(0);

    const sent = page.waitForResponse(response => isDocumentWrite(response.request()));
    await button.click();
    const response = await sent;
    expect([200, 303]).toContain(response.status());
    const request = response.request();
    const data = await new Request(request.url(), {
      method: 'POST',
      headers: { 'content-type': request.headers()['content-type'] },
      body: request.postDataBuffer(),
    }).formData();
    expect(JSON.parse(data.get('tp_json.Товары'))[0].Номенклатура).toBe(selected);
    expect(writes).toHaveLength(1);
  });
}
