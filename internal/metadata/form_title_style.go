package metadata

import "github.com/ivantit66/onebase/internal/csssafe"

// FormTabTitleCSS styles the title and active underline of a managed-form tab.
func FormTabTitleCSS(pages, page *FormElement) string {
	var css string
	if page != nil {
		if color := csssafe.Color(page.TitleColor); color != "" {
			css += "--ob-tab-color:" + color + ";color:" + color + ";"
		}
	}
	if pages != nil && pages.TabTitlesBold {
		css += "font-weight:700;font-size:15px;"
	} else if page != nil && page.TitleBold {
		css += "font-weight:700;"
	}
	return css
}

// FormFieldLabelCSS styles the caption of an input field.
func FormFieldLabelCSS(el *FormElement) string {
	if el == nil || el.Kind != FormElementField {
		return ""
	}
	if color := csssafe.Color(el.LabelColor); color != "" {
		return "color:" + color + ";"
	}
	return ""
}
