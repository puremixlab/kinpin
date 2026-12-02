(() => {
  const script = document.currentScript;
  const slug = script?.dataset.slug;
  const source = script?.dataset.site?.trim();
  if (!slug || !source) return;

  const messages = {
    zh: {
      title: '评论', name: '昵称（选填）', body: '留言', submit: '提交留言',
      anonymous: '读者', empty: '还没有评论。', older: '查看更早的评论',
      disabled: '这篇文章暂未开放评论。', loadError: '评论暂时无法加载。',
      sent: '已收到留言，站主审核后会显示。', sendError: '留言暂未提交成功，可以重试。',
      busy: '留言较多，请稍后再试。',
    },
    en: {
      title: 'Comments', name: 'Name (optional)', body: 'Comment', submit: 'Post comment',
      anonymous: 'Reader', empty: 'No comments yet.', older: 'Show older comments',
      disabled: 'Comments are closed for this article.', loadError: 'Comments could not be loaded.',
      sent: 'Comment received and awaiting review.', sendError: 'Your comment could not be sent. Try again.',
      busy: 'Comment intake is busy. Try again later.',
    },
  };
  const language = script.dataset.lang || document.documentElement.lang || navigator.language;
  const words = messages[language.toLowerCase().startsWith('zh') ? 'zh' : 'en'];

  function element(tag, text = '') {
    const node = document.createElement(tag);
    node.textContent = text;
    return node;
  }

  function newID() {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
    return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-');
  }

  async function findArticle() {
    const page = new URL(window.location.href);
    if (!page.pathname.endsWith('/') && !page.pathname.endsWith('/index.html')) {
      const last = page.pathname.split('/').at(-1);
      if (last.includes('.')) return null;
      page.pathname += '/';
    }
    try {
      const response = await fetch(new URL('article.json', page), { credentials: 'omit', redirect: 'error' });
      if (!response.ok) return null;
      const article = await response.json();
      if (typeof article.id !== 'string' || !/^[A-Za-z0-9-]{1,255}$/.test(article.id)) return null;
      if (article.articleType === 1 || article.externalLink) return null;
      return article.id;
    } catch {
      return null;
    }
  }

  function showComments(articleID) {
    const path = ['/api/v1/comments', encodeURIComponent(slug), encodeURIComponent(source), encodeURIComponent(articleID)].join('/');
    const endpoint = new URL(path, script.src);
    const request = { credentials: 'omit', referrerPolicy: 'no-referrer', redirect: 'error', cache: 'no-store' };
    const section = element('section');
    section.setAttribute('aria-label', words.title);
    section.dataset.kinpageComments = '';
    const root = section.attachShadow({ mode: 'open' });
    const css = element('link');
    css.rel = 'stylesheet';
    css.href = new URL('/comments.css', script.src).href;
    const heading = element('h2', words.title);
    const list = element('ul');
    const more = element('button', words.older);
    more.type = 'button';
    more.hidden = true;
    const listStatus = element('p');
    listStatus.setAttribute('role', 'status');
    const form = element('form');
    form.hidden = true;
    const name = element('input');
    name.type = 'text';
    name.maxLength = 40;
    name.autocomplete = 'nickname';
    const body = element('textarea');
    body.required = true;
    body.maxLength = 800;
    body.rows = 4;
    const nameLabel = element('label', words.name);
    const bodyLabel = element('label', words.body);
    nameLabel.append(name);
    bodyLabel.append(body);
    const submit = element('button', words.submit);
    submit.type = 'submit';
    const sent = element('p');
    sent.setAttribute('role', 'status');
    form.append(nameLabel, bodyLabel, submit, sent);
    root.append(css, heading, list, more, listStatus, form);

    let cursor = '';
    let draft;
    async function load() {
      more.disabled = true;
      listStatus.textContent = '';
      const url = new URL(endpoint);
      if (cursor) url.searchParams.set('before', cursor);
      try {
        const response = await fetch(url, request);
        if (response.status === 404) {
          form.hidden = more.hidden = true;
          listStatus.textContent = words.disabled;
          return;
        }
        if (!response.ok) throw new Error('load');
        const page = await response.json();
        for (const comment of page.comments) {
          const row = element('li');
          const byline = element('strong', comment.name || words.anonymous);
          const time = element('time');
          const date = new Date(comment.createdAt);
          if (!Number.isNaN(date.valueOf())) {
            time.dateTime = date.toISOString();
            time.textContent = date.toLocaleDateString();
          }
          row.append(byline, time, element('p', comment.body));
          list.append(row);
        }
        cursor = page.before || '';
        listStatus.textContent = list.childElementCount ? '' : words.empty;
        more.hidden = !cursor;
        form.hidden = false;
      } catch {
        listStatus.textContent = words.loadError;
      } finally {
        more.disabled = false;
      }
    }

    more.addEventListener('click', load);
    form.addEventListener('submit', async event => {
      event.preventDefault();
      const content = body.value.trim();
      const nickname = name.value.trim();
      if (!content || submit.disabled) return;
      submit.disabled = body.disabled = name.disabled = true;
      sent.textContent = '';
      try {
        if (!draft || draft.body !== content || draft.name !== nickname) {
          draft = { id: newID(), name: nickname, body: content };
        }
        const response = await fetch(endpoint, {
          ...request, method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(draft),
        });
        if (response.status === 429) {
          sent.textContent = words.busy;
          return;
        }
        if (!response.ok) throw new Error('submit');
        body.value = '';
        draft = undefined;
        sent.textContent = words.sent;
      } catch {
        sent.textContent = words.sendError;
      } finally {
        submit.disabled = body.disabled = name.disabled = false;
      }
    });

    const content = document.querySelector('article.reading, [data-page-type="blog"], main article, article')
      ?? document.querySelector('#main-content, main');
    if (content) content.append(section);
    else script.before(section);
    load();
  }

  findArticle().then(articleID => {
    if (articleID) showComments(articleID);
  });
})();
