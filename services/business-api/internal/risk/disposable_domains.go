package risk

import (
	"bufio"
	"errors"
	"os"
	"strings"

	"golang.org/x/net/idna"
)

type DisposableDomainPolicy interface {
	IsDisposable(domain string) bool
	Count() int
}

type DomainSet struct{ domains map[string]struct{} }

func EmptyDomainSet() *DomainSet { return &DomainSet{domains: map[string]struct{}{}} }

func LoadDomainSet(path string) (*DomainSet, error) {
	file, err := os.Open(strings.TrimSpace(path))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	set := EmptyDomainSet()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		domain, err := normalizeDomainEntry(line)
		if err != nil {
			return nil, err
		}
		set.domains[domain] = struct{}{}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return set, nil
}

func (s *DomainSet) IsDisposable(domain string) bool {
	if s == nil {
		return false
	}
	normalized, err := normalizeDomainEntry(domain)
	if err != nil {
		return false
	}
	_, ok := s.domains[normalized]
	return ok
}
func (s *DomainSet) Count() int {
	if s == nil {
		return 0
	}
	return len(s.domains)
}

func normalizeDomainEntry(value string) (string, error) {
	value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	if value == "" || strings.ContainsAny(value, "@/\\: \t") {
		return "", errors.New("invalid disposable email domain entry")
	}
	domain, err := idna.Lookup.ToASCII(value)
	if err != nil || len(domain) > 253 || !strings.Contains(domain, ".") {
		return "", errors.New("invalid disposable email domain entry")
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("invalid disposable email domain entry")
		}
		for _, char := range label {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
				return "", errors.New("invalid disposable email domain entry")
			}
		}
	}
	return domain, nil
}
