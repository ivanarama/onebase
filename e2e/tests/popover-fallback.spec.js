const { test, expect } = require('@playwright/test');
const path = require('node:path');

for (const legacy of [false, true]) {
  test(legacy ? 'Popover без нативного API' : 'Нативный Popover', async ({ page }) => {
    await page.setContent(`<!doctype html>
      <button id="open" popovertarget="menu">История</button>
      <div id="menu" popover="auto" data-ob-popover-compat>
        <button id="item">Строка</button>
      </div>
      <button id="outside">Вне меню</button>`);
    if (legacy) {
      await page.evaluate(() => {
        Object.defineProperty(HTMLElement.prototype, 'showPopover', { value: undefined });
        Object.defineProperty(HTMLElement.prototype, 'hidePopover', { value: undefined });
      });
    }
    await page.addScriptTag({ path: path.resolve(__dirname, '../../internal/ui/static/ui.js') });
    const trigger = page.locator('#open');
    const menu = page.locator('#menu');
    await expect(menu).toBeHidden();
    await trigger.click();
    await expect(menu).toBeVisible();
    if (legacy) {
      await expect(trigger).toHaveAttribute('aria-expanded', 'true');
    } else {
      await expect(menu).not.toHaveAttribute('data-ob-popover-open', '');
    }
    await page.locator('#item').focus();
    await page.keyboard.press('Escape');
    await expect(menu).toBeHidden();
    await expect(trigger).toBeFocused();
    await trigger.click();
    await expect(menu).toBeVisible();
    await page.locator('#outside').click();
    await expect(menu).toBeHidden();
  });
}
