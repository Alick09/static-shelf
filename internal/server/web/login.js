const form = document.getElementById('login');
const error = document.getElementById('error');

form.addEventListener('submit', async (event) => {
  event.preventDefault();
  const button = form.querySelector('button');
  button.disabled = true;
  error.hidden = true;
  try {
    const response = await fetch('/-/api/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: form.password.value }),
    });
    if (response.ok) {
      location.reload();
      return;
    }
    const body = await response.json().catch(() => ({}));
    error.textContent = body.error || 'Sign-in failed. Try again.';
  } catch {
    error.textContent = 'The server does not respond. Check your connection.';
  }
  error.hidden = false;
  button.disabled = false;
  form.password.select();
});
