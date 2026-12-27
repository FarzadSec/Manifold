package panel

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	ldaputil "github.com/mhsanaei/3x-ui/v3/internal/util/ldap"
	"github.com/mhsanaei/3x-ui/v3/internal/util/random"
	"github.com/mhsanaei/3x-ui/v3/internal/util/totp"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// UserService provides business logic for user management and authentication.
// It handles user creation, login, password management, and 2FA operations.
type UserService struct {
	settingService service.SettingService
}

// GetFirstUser retrieves the first user from the database.
// This is typically used for initial setup or when there's only one admin user.
func (s *UserService) GetFirstUser() (*model.User, error) {
	db := database.GetDB()

	user := &model.User{}
	err := db.Model(model.User{}).
		Order("is_owner DESC").Order("id").
		First(user).
		Error
	if err != nil {
		return nil, err
	}
	return user, nil
}

// HasDefaultCredential reports that nobody has chosen the login yet: a database
// holds no user before the first start, and an older one may still hold admin/admin.
func (s *UserService) HasDefaultCredential() (bool, error) {
	user, err := s.GetFirstUser()
	if database.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return user.Username == "admin" && crypto.CheckPasswordHash(user.Password, "admin"), nil
}

func (s *UserService) CheckUser(username string, password string, twoFactorCode string) (*model.User, error) {
	db := database.GetDB()

	user := &model.User{}

	err := db.Model(model.User{}).
		Where("username = ?", username).
		First(user).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		user = nil
	} else if err != nil {
		logger.Warning("check user err:", err)
		return nil, err
	}

	if !s.passwordOpens(user, username, password) {
		return nil, errors.New("invalid credentials")
	}

	if user.TwoFactorEnabled && !totp.VerifyWithSkew(user.TwoFactorSecret, twoFactorCode, time.Now()) {
		return nil, errors.New("invalid 2fa code")
	}

	return user, nil
}

// ConfirmPassword checks the password a signed-in person gives again for a change to its own login.
func (s *UserService) ConfirmPassword(user *model.User, password string) error {
	if password == "" || !s.passwordOpens(user, user.Username, password) {
		return errors.New("the current password is wrong")
	}
	return nil
}

// nobodysHash is compared with when no account has the name, so that takes as long as a wrong password.
var nobodysHash = sync.OnceValue(func() string {
	hash, _ := crypto.HashPasswordAsBcrypt(random.Seq(32))
	return hash
})

// passwordOpens tries the account's own password, then the directory where one is in use. A nil
// user, or one the directory may not open, goes through the same steps and is refused at the end.
func (s *UserService) passwordOpens(user *model.User, username, password string) bool {
	hash := nobodysHash()
	if user != nil {
		hash = user.Password
	}
	if crypto.CheckPasswordHash(hash, password) && user != nil {
		return true
	}
	if enabled, _ := s.settingService.GetLdapEnable(); !enabled {
		return false
	}
	mayOpen := user != nil && (!user.IsOwner || user.LdapLogin)
	if !mayOpen {
		password = random.Seq(32)
		if user != nil {
			logger.Warning("login: LDAP does not open the owner's account until the owner allows it in its own admin entry")
		}
	}
	ok, err := ldaputil.AuthenticateUser(s.ldapConfig(), username, password)
	return mayOpen && ok && err == nil
}

func (s *UserService) ldapConfig() ldaputil.Config {
	host, _ := s.settingService.GetLdapHost()
	port, _ := s.settingService.GetLdapPort()
	useTLS, _ := s.settingService.GetLdapUseTLS()
	skipVerify, _ := s.settingService.GetLdapInsecureSkipVerify()
	bindDN, _ := s.settingService.GetLdapBindDN()
	ldapPass, _ := s.settingService.GetLdapPassword()
	baseDN, _ := s.settingService.GetLdapBaseDN()
	userFilter, _ := s.settingService.GetLdapUserFilter()
	userAttr, _ := s.settingService.GetLdapUserAttr()
	return ldaputil.Config{
		Host:               host,
		Port:               port,
		UseTLS:             useTLS,
		InsecureSkipVerify: skipVerify,
		BindDN:             bindDN,
		Password:           ldapPass,
		BaseDN:             baseDN,
		UserFilter:         userFilter,
		UserAttr:           userAttr,
	}
}

// BumpLoginEpochFor ends every session of one account.
func (s *UserService) BumpLoginEpochFor(id int) error {
	return database.GetDB().Model(model.User{}).Where("id = ?", id).
		Update("login_epoch", gorm.Expr("login_epoch + 1")).Error
}

func (s *UserService) BumpLoginEpoch() error {
	db := database.GetDB()
	return db.Model(model.User{}).
		Where("1 = 1").
		Update("login_epoch", gorm.Expr("login_epoch + 1")).
		Error
}

func (s *UserService) UpdateUser(id int, username string, password string) error {
	if len(username) > MaxUsernameLength {
		return fmt.Errorf("username can not be longer than %d bytes", MaxUsernameLength)
	}
	db := database.GetDB()
	if err := checkUsernameFree(db, username, id); err != nil {
		return err
	}
	hashedPassword, err := crypto.HashPasswordAsBcrypt(password)
	if err != nil {
		return err
	}

	return db.Model(model.User{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"username":           username,
			"password":           hashedPassword,
			"login_epoch":        gorm.Expr("login_epoch + 1"),
			"two_factor_enabled": false,
			"two_factor_secret":  "",
		}).
		Error
}

func (s *UserService) UpdateFirstUser(username string, password string) error {
	if username == "" {
		return errors.New("username can not be empty")
	} else if len(username) > MaxUsernameLength {
		return fmt.Errorf("username can not be longer than %d bytes", MaxUsernameLength)
	} else if password == "" {
		return errors.New("password can not be empty")
	}
	hashedPassword, er := crypto.HashPasswordAsBcrypt(password)

	if er != nil {
		return er
	}

	db := database.GetDB()
	user := &model.User{}
	err := db.Model(model.User{}).Order("is_owner DESC").Order("id").First(user).Error
	if database.IsNotFound(err) {
		user.Username = username
		user.Password = hashedPassword
		user.Tier, user.IsOwner, user.MayEditUsers = "admin", true, true
		return db.Model(model.User{}).Create(user).Error
	} else if err != nil {
		return err
	}
	if err := checkUsernameFree(db, username, user.Id); err != nil {
		return err
	}
	user.Username = username
	user.Password = hashedPassword
	user.LoginEpoch++
	return db.Save(user).Error
}

// checkUsernameFree refuses a username another account has, compared without letter case; an account
// may keep the one it has.
func checkUsernameFree(db *gorm.DB, username string, id int) error {
	var users []model.User
	if err := db.Select("id", "username").Find(&users).Error; err != nil {
		return err
	}
	for _, u := range users {
		if u.Id == id && u.Username == username {
			return nil
		}
	}
	for _, u := range users {
		if u.Id != id && strings.EqualFold(strings.TrimSpace(u.Username), strings.TrimSpace(username)) {
			return errors.New("that username is taken")
		}
	}
	return nil
}

// MaxUsernameLength bounds a panel username: the login route refuses longer names before
// logging or recording them, so no stored name may exceed it.
const MaxUsernameLength = 256
