// The words that ordinary sign in pages use, in the common languages.
//
// Every list is matched against text that went through plain(), and the lists go
// through it as well, so an accent, a capital or userName against user_name never
// decides anything.

/** plain is text with case, accents and joined words taken out of the way. */
export function plain(text: string): string {
  return text
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .normalize('NFKD').replace(/[\u0300-\u036f]/g, '').normalize('NFC')
    .toLowerCase()
    // The dotless i of Turkish and the apostrophes of French.
    .replace(/\u0131/g, 'i').replace(/[\u2018\u2019\u02bc]/g, "'")
    .replace(/[^\p{L}\p{N}\p{M}']+/gu, ' ')
    // Chinese buttons are often spaced out, two characters with a gap between them.
    .replace(/(?<=\p{Script=Han}) (?=\p{Script=Han})/gu, '').trim();
}

/** A word of an alphabet with spaces has to stand alone; one of a script written
 *  without spaces, or of a language that bends its endings, only has to be there. */
function words(alone: string, anywhere: string): RegExp {
  const list = (s: string) => s.split('|').map(plain).filter(Boolean).join('|');
  return new RegExp(`(?<![\\p{L}\\p{N}])(?:${list(alone)})(?![\\p{L}\\p{N}])|${list(anywhere)}`, 'u');
}

export const EMAIL = words(
  'email|e mail|mail|emails|courriel|correo|correio|e posta|eposta|epost|posta elettronica|mejl|eposti',
  'email|почт|sahkopost|メール|邮箱|郵箱|电子邮件|電子郵件|信箱|이메일|بريد|דוא|อีเมล|ईमेल|thu dien tu',
);

export const USERNAME = words(
  'user|user name|username|user id|userid|uid|login|login id|login name|loginid|user login|account|account name|account id'
  + '|screen name|nick|nickname|handle|identifier|identity|member id|kennung|nutzer|benutzer|konto|compte|utilisateur|usuario|utilizador'
  + '|utente|gebruiker|bruger|bruker|kullanici|kullanici adi|log|loginfmt|tunnus|nama pengguna',
  'username|user name|benutzername|nutzername|anmeldename|identifiant|nom d\'utilisateur|nombre de usuario|nome de usuario'
  + '|nome utente|gebruikersnaam|uzytkownik|пользовател|логин|anvandarnamn|brugernavn|brukernavn|kayttaj|uzivatel|felhasznalo'
  + '|utilizator|χρηστη|ユーザー|ログインid|用户|用戶|使用者|账号|帐号|帳號|账户|사용자|아이디|المستخدم|משתמש|dang nhap|nguoi dung|ชื่อผู้ใช้|उपयोगकर्ता',
);

export const PHONE = words(
  'phone|mobile|tel|telephone|cell|telefon|telefono|telefone|telefoon|movil|celular|handy|portable|cellulare|telefonnummer',
  'phone|телефон|電話|电话|手机|手機|전화|휴대폰|هاتف|טלפון',
);

/** A field that is beside a sign in and is never who signs in. */
export const NOT_WHO = words(
  'search|q|query|suche|suchen|recherche|rechercher|buscar|pesquisar|cerca|zoeken|szukaj|ara|sok|captcha|coupon|promo|zip|postcode'
  + '|organization|organisation|organisationsname|org|tenant|workspace|company|firma|unternehmen|entreprise|empresa|azienda|bedrijf|mandant|domain|subdomain|team|realm|server|host|url|website|site'
  + '|code|otp|token|pin|totp|2fa|mfa|first name|last name|full name|given name|family name|vorname|nachname|prenom|apellido|apellidos|sobrenome|cognome'
  + '|database|db|dbname|smtp|proxy|message|subject|address line|city',
  'captcha|поиск|検索|搜索|검색|организац|компани|会社|公司|企业|회사|验证码|驗證碼|認証コード|인증번호',
);

export const PERSON_NAME = words(
  'first name|last name|full name|given name|family name|your name|firstname|lastname|fname|lname|vorname|nachname|prenom|apellido|apellidos|sobrenome|cognome|voornaam|achternaam|imie|nazwisko',
  'фамили|氏名|姓名|성명',
);

/** Words that can only mean a code to sign in with. */
export const CODE = words(
  'otp|totp|2fa|mfa|one time code|one time password|one time passcode|verification code|authentication code|authenticator code|security code|login code|sign in code|access code'
  + '|bestatigungscode|einmalcode|codigo de verificacion|codigo de verificacao|codigo de seguridad|code de verification|code de securite|codice di verifica|verificatiecode|dogrulama kodu|kod weryfikacyjny',
  '验证码|驗證碼|認証コード|確認コード|ワンタイム|인증번호|인증 코드|код подтвержд|одноразов',
);

/** A field that says no more than "code". */
export const ANY_CODE = words('code|codes|passcode|pin|token|codigo|codice|kod', '验证|コード|코드|код');

/** Codes that are about money, places or invitations. */
export const OTHER_CODE = words(
  'promo|promotion|promotional|promocode|coupon|discount|voucher|gift|gift card|invite|invitation|referral|postal|post|zip|zipcode|postcode|country|area|dial|sort|product|qr|rabatt|gutschein|einladung|plz|remise|parrainage|descuento|cupon|cupom|desconto|sconto|korting|tax|vat',
  'promo|coupon|voucher|invit|优惠|邀请|邮政|クーポン|招待|郵便|할인|초대|우편|промо|скидк|приглаш',
);

/** What a page says over the second step of a sign in. */
export const SECOND_STEP = words(
  'two factor|2 factor|two step|2 step|second factor|second step|authenticator|one time|verify your identity|verify it s you|verify it\'s you|verify your email|check your email|check your mail|check your inbox|check your phone|we sent|digit code|verification|bestatigen|zwei faktor|verificacion|verificacao|verification en deux|verifica in due',
  '两步|二步|二段階|2단계|двухфактор',
);

/** A password that opens something other than an account. */
export const OTHER_PASSWORD = words(
  'smtp|imap|pop3|ftp|database|db|wifi|wi fi|proxy|encryption|master|keystore|certificate|zip|pdf|bind',
  '数据库|データベース',
);

export const SIGN_IN = words(
  'sign in|signin|log in|login|log on|logon|sign on|log me in|anmelden|anmeldung|einloggen|connexion|connecter|se connecter|connectez vous|s\'identifier|identifiez vous|me connecter'
  + '|iniciar sesion|inicia sesion|inicio de sesion|entrar|acceder|acceso|ingresar|iniciar sessao|inicie sessao|accedi|accesso|entra|inloggen|aanmelden'
  + '|giris|giris yap|oturum ac|logga in|inloggning|log ind|logg inn|logg pa|kirjaudu|masuk|conectare|autentificare|sessions|user session',
  'zaloguj|logowanie|войти|вход|авториз|prihlasit|prihlaseni|bejelentkez|συνδεση|εισοδος|ログイン|サインイン|登录|登入|登陆|登錄|로그인'
  + '|تسجيل الدخول|دخول|התחבר|כניסה|dang nhap|เข้าสู่ระบบ|लॉग इन',
);

export const SIGN_UP = words(
  'sign up|signup|register|registration|registering|new user|new customer|create account|create an account|create your account|create my account|create a free account|create free account|new account|open an account'
  + '|join|join now|join us|join free|join for free|get started|get started free|start free trial|start your free trial|start trial|free trial|start for free'
  + '|registrieren|registrierung|konto erstellen|konto anlegen|inscription|s\'inscrire|inscrivez vous|creer un compte|creer mon compte|registrarse|registrate|registro|crear cuenta|crear una cuenta|crear mi cuenta'
  + '|criar conta|criar uma conta|registar|registre se|registrati|registrazione|crea account|crea un account|iscriviti|registreren|account aanmaken|kayit ol|kaydol|uye ol|hesap olustur|registrera|skapa konto|bli medlem|opret|opret konto|registrer|opprett konto'
  + '|luo tili|daftar|activate|activation|set password|set your password|choose a password',
  'cadastr|zarejestruj|rejestracj|zaloz konto|зарегистр|регистрац|rekisteroidy|registrovat|registrace|regisztr|εγγραφη|新規登録|会員登録|アカウント作成|注册|註冊|회원가입|가입하기|انشاء حساب|إنشاء حساب|הרשמה|הירשם|dang ky|สมัคร',
);

/** Forms that ask for an address or a password and sign nobody in. */
export const OTHER_FORM = words(
  'newsletter|subscribe|subscription|notify me|waitlist|waiting list|mailing list|invite|unsubscribe|contact|abonnieren|abonner|s\'abonner|suscribirse|suscribete|assinar|abonneren|abone ol'
  + '|forgot|forgotten|reset|recover|recovery|reset password|change password|update password|new password|passwort zurucksetzen|passwort vergessen|reinitialiser|mot de passe oublie|restablecer|recuperar|redefinir|reimpostare|recupera'
  + '|search|suchen|rechercher|buscar|cerca|unlock|protected|test connection|install|setup|database|checkout|guest|track|donate|delete|share',
  'newsletter|подпис|購読|订阅|訂閱|구독|восстанов|パスワード再設定|再発行|重置|找回|재설정',
);

export const NEXT = new RegExp(`^(?:${[
  'next', 'next step', 'continue', 'submit', 'ok', 'go', 'proceed', 'enter', 'send', 'weiter', 'fortfahren', 'absenden', 'suivant', 'continuer', 'valider', 'envoyer',
  'siguiente', 'continuar', 'enviar', 'seguinte', 'avancar', 'proximo', 'avanti', 'continua', 'prosegui', 'invia', 'volgende', 'doorgaan', 'verder',
  'dalej', 'kontynuuj', 'далее', 'продолжить', 'devam', 'devam et', 'ileri', 'nasta', 'fortsatt', 'naeste', 'fortsaet', 'neste', 'jatka', 'seuraava',
  'pokracovat', 'dalsi', 'tovabb', '次へ', '続行', '続ける', '次に進む', '下一步', '继续', '繼續', '다음', '계속', 'التالي', 'متابعة', 'הבא', 'המשך', 'tiep tuc', 'lanjut', 'ถัดไป',
].map(plain).join('|')})$`, 'u');

/** A control that shows, hides or remembers, or goes to somebody else's login. */
const ASIDE = words(
  'entra id|show|hide|reveal|toggle|forgot|cancel|close|back|clear|passkey|biometric|google|github|gitlab|microsoft|apple|facebook|twitter|linkedin|slack|discord|okta|azure|sso|saml|openid|single sign on|qr|ldap'
  + '|anzeigen|afficher|mostrar|mostra|weergeven|pokaz|abbrechen|annuler|cancelar|annulla',
  'показать|表示|显示|보기|vergessen|oublie|olvid|esquec|dimentic|vergeten|忘れ|忘记',
);
export const isAside = (text: string): boolean => ASIDE.test(plain(text));

/** A control that asks for a link or a code to be sent. */
export const SEND_LINK = new RegExp(
  '^(?:(?:send|email|mail|get|request|text)(?: me| us)?(?: a| an| the| my)?(?: magic| secure| sign ?in| log ?in| one ?time| verification| login)*(?: link| code)(?: by email)?'
  + '|(?:continue|sign in|log in) with (?:email|e mail)|link senden|code senden|envoyer (?:le|un) (?:lien|code)|enviar (?:el |un |o |um )?(?:enlace|codigo|link))$', 'u');

/** A control whose whole name is that it opens the form to sign in with, and nobody
 *  else's: "Log in", "Sign in with email", "Use password instead". */
export function opensForm(text: string): boolean {
  const t = plain(text);
  if (t.length === 0 || t.length > 40 || isAside(t) || SIGN_UP.test(t) || OTHER_FORM.test(t)) return false;
  const rest = t.replace(new RegExp(SIGN_IN.source, 'gu'), ' ').replace(
    /(?<!\p{L})(?:with|using|via|use|your|a|an|the|my|to|instead|or|and|here|mit|per|avec|par|con|com|tu|su|votre|son|sa|continue|account|email|e mail|mail|password|username|passwort|mot de passe|contrasena|senha)(?!\p{L})/gu, ' ')
    .replace(/密码|密碼|账号|帐号|帳號|邮箱|郵箱|使用|パスワード|メールアドレス|メール|で|する|비밀번호|이메일|로|하기|по паролю|паролем|с паролем/gu, ' ').trim();
  if (rest !== '') return false;
  return SIGN_IN.test(t) || /^(?:use|continue with|continue using)(?: your| a)? (?:email|e mail|password|username)/.test(t);
}
