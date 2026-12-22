/* AppManager Pro — logic giao diện (Alpine.js).
   Các phần ở app-*.js, gộp lại đúng một dashboardApp() như trước. */
    function dashboardApp() {
      const dict = window.AMP_I18N;

      const gradients = [
        'bg-linear-to-br from-sky-500 to-indigo-600',
        'bg-linear-to-br from-emerald-500 to-teal-600',
        'bg-linear-to-br from-violet-500 to-fuchsia-600',
        'bg-linear-to-br from-amber-500 to-orange-600'
      ];

      const out = {};
      for (const part of window.AMP_PARTS) {
        const src = part.call(this, dict, gradients);
        for (const key of Reflect.ownKeys(src)) {
          Object.defineProperty(out, key, Object.getOwnPropertyDescriptor(src, key));
        }
      }
      return out;
    }
