(() => {
  const script = document.currentScript;
  const slug = script?.dataset.slug;
  const source = script?.dataset.site?.trim();
  if (!slug || !source) return;

  const messages = {
    zh: {
      title: '评论', policy: '留言经站主审核后公开', name: '昵称（选填）', namePlaceholder: '怎么称呼', body: '留言',
      bodyPlaceholder: '写下你的想法…', submit: '发布评论', submitting: '正在提交…',
      anonymous: '读者', empty: '还没有评论，来写下第一条留言吧。', older: '加载更早的评论',
      loading: '正在加载评论…', disabled: '这篇文章暂未开放评论。', loadError: '评论暂时无法加载，请稍后刷新。',
      missingBody: '请先填写留言内容再发布。',
      sent: '已收到留言，站主审核后会公开显示。', sendError: '留言暂未提交成功，请检查网络后重试。',
      busy: '留言较多，请稍后再试。',
    },
    en: {
      title: 'Comments', policy: 'Moderated before publishing', name: 'Name (optional)', namePlaceholder: 'Your name', body: 'Comment',
      bodyPlaceholder: 'Share your thoughts…', submit: 'Post comment', submitting: 'Posting…',
      anonymous: 'Reader', empty: 'No comments yet. Be the first to reply.', older: 'Load older comments',
      loading: 'Loading comments…', disabled: 'Comments are closed for this article.', loadError: 'Comments could not be loaded. Refresh to retry.',
      missingBody: 'Write a comment before posting.',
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
    const header = element('header');
    header.className = 'kc-header';
    const titleGroup = element('div');
    titleGroup.className = 'kc-title-group';
    const heading = element('h2', words.title);
    const countBadge = element('span');
    countBadge.className = 'kc-count';
    countBadge.hidden = true;
    titleGroup.append(heading, countBadge);
    const policyNote = element('span', words.policy);
    policyNote.className = 'kc-policy-note';
    header.append(titleGroup, policyNote);

    const skeletons = element('div');
    skeletons.className = 'kc-skeletons';
    skeletons.setAttribute('aria-label', words.loading);
    for (let i = 0; i < 2; i++) {
      const card = element('div');
      card.className = 'kc-skeleton-card';
      const av = element('span');
      av.className = 'kc-skel-avatar';
      const lines = element('div');
      lines.className = 'kc-skel-lines';
      const l1 = element('span');
      l1.className = 'kc-skel-line kc-skel-line--short';
      const l2 = element('span');
      l2.className = 'kc-skel-line kc-skel-line--long';
      lines.append(l1, l2);
      card.append(av, lines);
      skeletons.append(card);
    }

    const list = element('ul');
    list.className = 'kc-list';
    const more = element('button', words.older);
    more.type = 'button';
    more.className = 'kc-more';
    more.hidden = true;
    const listStatus = element('p');
    listStatus.className = 'kc-status';
    listStatus.setAttribute('role', 'status');
    listStatus.hidden = true;

    const form = element('form');
    form.className = 'kc-form';
    form.noValidate = true;
    form.hidden = true;
    const name = element('input');
    name.type = 'text';
    name.maxLength = 40;
    name.placeholder = words.namePlaceholder;
    name.autocomplete = 'nickname';
    const body = element('textarea');
    body.required = true;
    body.maxLength = 800;
    body.rows = 4;
    body.placeholder = words.bodyPlaceholder;
    const nameLabel = element('label');
    nameLabel.className = 'kc-field';
    const nameRow = element('span', words.name);
    nameRow.className = 'kc-label-row';
    nameLabel.append(nameRow, name);

    const bodyHead = element('div');
    bodyHead.className = 'kc-label-row';
    const bodyLabelText = element('span', words.body);
    const charCount = element('span', '0/800');
    charCount.className = 'kc-char-count';
    bodyHead.append(bodyLabelText, charCount);
    const bodyLabel = element('label');
    bodyLabel.className = 'kc-field';
    bodyLabel.append(bodyHead, body);

    const formFooter = element('div');
    formFooter.className = 'kc-form-footer';
    const submit = element('button', words.submit);
    submit.type = 'submit';
    submit.className = 'kc-submit';
    const sent = element('p');
    sent.className = 'kc-feedback';
    sent.setAttribute('role', 'status');
    formFooter.append(submit, sent);
    form.append(nameLabel, bodyLabel, formFooter);
    root.append(css, header, skeletons, list, more, listStatus, form);

    function syncCharCount() {
      const len = body.value.length;
      charCount.textContent = `${len}/800`;
      if (len >= 800) charCount.dataset.state = 'error';
      else if (len >= 720) charCount.dataset.state = 'warn';
      else delete charCount.dataset.state;
      if (body.hasAttribute('aria-invalid') && body.value.trim()) {
        body.removeAttribute('aria-invalid');
        sent.textContent = '';
        delete sent.dataset.tone;
      }
    }
    body.addEventListener('input', syncCharCount);

    let cursor = '';
    let draft;
    async function load() {
      more.disabled = true;
      if (!list.childElementCount) {
        skeletons.hidden = false;
        listStatus.hidden = true;
      } else {
        more.dataset.state = 'loading';
      }
      const url = new URL(endpoint);
      if (cursor) url.searchParams.set('before', cursor);
      try {
        const response = await fetch(url, request);
        skeletons.hidden = true;
        if (response.status === 404) {
          form.hidden = more.hidden = policyNote.hidden = true;
          listStatus.hidden = false;
          listStatus.textContent = words.disabled;
          listStatus.dataset.tone = 'muted';
          return;
        }
        if (!response.ok) throw new Error('load');
        const page = await response.json();
        for (const comment of page.comments) {
          const row = element('li');
          row.className = 'kc-item';
          const authorName = comment.name || words.anonymous;
          const avatar = element('span', Array.from(authorName)[0]?.toUpperCase() || '?');
          avatar.className = 'kc-avatar';
          avatar.setAttribute('aria-hidden', 'true');
          const head = element('div');
          head.className = 'kc-item-head';
          const byline = element('strong', authorName);
          byline.className = 'kc-author';
          const time = element('time');
          time.className = 'kc-time';
          const date = new Date(comment.createdAt);
          if (!Number.isNaN(date.valueOf())) {
            time.dateTime = date.toISOString();
            time.textContent = date.toLocaleDateString();
          }
          head.append(byline, time);
          const contentEl = element('p', comment.body);
          contentEl.className = 'kc-body';
          row.append(avatar, head, contentEl);
          list.append(row);
        }
        if (list.childElementCount > 0) {
          countBadge.hidden = false;
          countBadge.textContent = String(list.childElementCount) + (page.before ? '+' : '');
        }
        cursor = page.before || '';
        if (list.childElementCount) {
          listStatus.hidden = true;
          listStatus.textContent = '';
          delete listStatus.dataset.tone;
        } else {
          listStatus.hidden = false;
          listStatus.textContent = words.empty;
          listStatus.dataset.tone = 'empty';
        }
        more.hidden = !cursor;
        form.hidden = false;
      } catch {
        skeletons.hidden = true;
        listStatus.hidden = false;
        listStatus.textContent = words.loadError;
        listStatus.dataset.tone = 'error';
      } finally {
        more.disabled = false;
        delete more.dataset.state;
      }
    }

    more.addEventListener('click', load);
    form.addEventListener('submit', async event => {
      event.preventDefault();
      if (submit.disabled) return;
      const content = body.value.trim();
      const nickname = name.value.trim();
      if (!content) {
        body.setAttribute('aria-invalid', 'true');
        sent.textContent = words.missingBody;
        sent.dataset.tone = 'error';
        body.focus();
        return;
      }
      body.removeAttribute('aria-invalid');
      submit.disabled = body.disabled = name.disabled = true;
      submit.dataset.state = 'loading';
      submit.textContent = words.submitting;
      sent.textContent = '';
      delete sent.dataset.tone;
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
          sent.dataset.tone = 'warn';
          return;
        }
        if (!response.ok) throw new Error('submit');
        body.value = '';
        syncCharCount();
        draft = undefined;
        sent.textContent = words.sent;
        sent.dataset.tone = 'ok';
      } catch {
        sent.textContent = words.sendError;
        sent.dataset.tone = 'error';
      } finally {
        submit.disabled = body.disabled = name.disabled = false;
        delete submit.dataset.state;
        submit.textContent = words.submit;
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
